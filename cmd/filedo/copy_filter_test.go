//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func buildFilterTestProjectTree(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "proj")
	files := map[string]string{
		"README.md":                                 "project readme",
		filepath.Join("src", "main.go"):             "package main\n",
		filepath.Join("src", "signing.jks"):         "keystore-bytes",
		filepath.Join("nested", "keys", "prod.JKS"): "prod-keystore",
		filepath.Join("build", "out.exe"):           "compiled-binary",
		filepath.Join("build", "cache", "temp.obj"): "obj",
		filepath.Join("app", "build", "debug.apk"):  "apk",
		filepath.Join("docs", "notes.tmp"):          "scratch",
	}
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, relDir := range []string{
		"empty-top",
		filepath.Join("empty-parent", "empty-child"),
		filepath.Join("src", "empty-nested"),
	} {
		if err := os.MkdirAll(filepath.Join(root, relDir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func assertPathExists(t *testing.T, p string, wantDir bool) {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatalf("expected %s to exist: %v", p, err)
	}
	if info.IsDir() != wantDir {
		t.Fatalf("path %s isDir=%v, want %v", p, info.IsDir(), wantDir)
	}
}

func assertPathMissing(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be absent, got err=%v", p, err)
	}
}

func TestParseCopyFlags_EmptyDirsAndExcludeValidation(t *testing.T) {
	saved := snapshotCopyFlags()
	t.Cleanup(func() { restoreCopyFlags(saved) })

	if err := parseCopyFlags("copy", nil); err != nil {
		t.Fatalf("default parseCopyFlags: %v", err)
	}
	if copySkipEmptyDirs {
		t.Fatal("default copySkipEmptyDirs = true, want false (keep empty dirs by default)")
	}
	if copyExcludes != nil {
		t.Fatalf("default copyExcludes = %+v, want nil", copyExcludes)
	}

	if err := parseCopyFlags("copy", []string{"--no-keep-empty-dirs"}); err != nil {
		t.Fatalf("--no-keep-empty-dirs: %v", err)
	}
	if !copySkipEmptyDirs {
		t.Fatal("--no-keep-empty-dirs did not set copySkipEmptyDirs")
	}

	if err := parseCopyFlags("copy", []string{"--keep-empty-dirs=false"}); err != nil {
		t.Fatalf("--keep-empty-dirs=false: %v", err)
	}
	if !copySkipEmptyDirs {
		t.Fatal("--keep-empty-dirs=false did not set copySkipEmptyDirs")
	}

	if err := parseCopyFlags("copy", []string{"--no-keep-empty-dirs", "--keep-empty-dirs"}); err != nil {
		t.Fatalf("--no-keep-empty-dirs then --keep-empty-dirs: %v", err)
	}
	if copySkipEmptyDirs {
		t.Fatal("--keep-empty-dirs did not re-enable keeping empty dirs")
	}

	if err := parseCopyFlags("copy", []string{
		"--exclude-dir", "build",
		"--exclude-dir=BUILD/",
		"-exclude-dir", ".git",
		"--exclude-file", "*.jks",
		"--exclude-file=*.tmp",
	}); err != nil {
		t.Fatalf("repeatable excludes: %v", err)
	}
	if copyExcludes == nil || len(copyExcludes.rules) != 4 {
		t.Fatalf("expected 4 deduplicated rules, got %+v", copyExcludes)
	}
	if !copyExcludes.matchesDir("build", "build") || !copyExcludes.matchesDir("Build", filepath.Join("app", "Build")) {
		t.Fatal("case-insensitive dir match failed")
	}
	if copyExcludes.matchesDir("build", ".") {
		t.Fatal("source root '.' must never be excluded")
	}
	if !copyExcludes.matchesFile("release.JKS", filepath.Join("keys", "release.JKS")) {
		t.Fatal("case-insensitive file glob match failed")
	}

	if err := parseCopyFlags("copy", []string{"--exclude-dir", "backup[1]"}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"Backup[1]": true, "backup1": true, "backup": false} {
		if got := copyExcludes.matchesDir(name, name); got != want {
			t.Errorf("--exclude-dir backup[1] leaves out %s: %v, want %v", name, got, want)
		}
	}

	for _, bad := range [][]string{
		{"--exclude-dir"},
		{"--exclude-file"},
		{"--exclude-dir", ""},
		{"--exclude-dir", "   "},
		{"--exclude-dir", "./"},
		{"--exclude-file", ""},
		{"--exclude-file", "dir/"},
		{"--exclude-dir", "[bad"},
		{"--exclude-file", "[unclosed"},
		{"--keep-empty-dirs=maybe"},
		{"--replace=true"},
	} {
		err := parseCopyFlags("copy", bad)
		if err == nil {
			t.Errorf("parseCopyFlags(%v) unexpectedly succeeded", bad)
			continue
		}
		if code := failureExitCode(err); code != 10 {
			t.Errorf("parseCopyFlags(%v) exit=%d, want 10 (err=%v)", bad, code, err)
		}
	}
}

func TestCopyReplace_KeepsEmptySubfoldersByDefaultAndSkipsWithFlag(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := buildFilterTestProjectTree(t)

	// Default `copy <src> <dst> replace` must preserve every empty subfolder.
	dstKeep := filepath.Join(work, "dst-replace-keep")
	ans, raw, code := runJSONDispatch(t, "copy", src, dstKeep, "replace", "--json")
	if code != 0 {
		t.Fatalf("copy replace exited %d, want 0 (%s)", code, raw)
	}
	assertPathExists(t, filepath.Join(dstKeep, "empty-top"), true)
	assertPathExists(t, filepath.Join(dstKeep, "empty-parent", "empty-child"), true)
	assertPathExists(t, filepath.Join(dstKeep, "src", "empty-nested"), true)
	assertPathExists(t, filepath.Join(dstKeep, "README.md"), false)

	// Undo of `copy replace` must also remove the created empty subfolders.
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("copy replace missing undo metadata: %+v (%s)", ans.Undo, raw)
	}
	_, undoRaw, undoCode := runJSONDispatch(t, "undo", strconv.FormatInt(ans.Undo.RunID, 10), "--json")
	if undoCode != 0 {
		t.Fatalf("undo copy replace exited %d: %s", undoCode, undoRaw)
	}
	assertPathMissing(t, filepath.Join(dstKeep, "empty-top"))
	assertPathMissing(t, filepath.Join(dstKeep, "empty-parent", "empty-child"))

	// `--no-keep-empty-dirs` skips empty subfolders while still creating parents of copied files.
	dstSkip := filepath.Join(work, "dst-replace-skip")
	_, rawSkip, codeSkip := runJSONDispatch(t, "copy", src, dstSkip, "replace", "--no-keep-empty-dirs", "--json")
	if codeSkip != 0 {
		t.Fatalf("copy replace --no-keep-empty-dirs exited %d: %s", codeSkip, rawSkip)
	}
	assertPathExists(t, filepath.Join(dstSkip, "src", "main.go"), false)
	assertPathMissing(t, filepath.Join(dstSkip, "empty-top"))
	assertPathMissing(t, filepath.Join(dstSkip, "empty-parent"))
	assertPathMissing(t, filepath.Join(dstSkip, "src", "empty-nested"))

	// Plain copy (no replace) with `--no-keep-empty-dirs` also skips empty subfolders.
	dstPlainSkip := filepath.Join(work, "dst-plain-skip")
	_, rawPlain, codePlain := runJSONDispatch(t, "copy", src, dstPlainSkip, "--no-keep-empty-dirs", "--json")
	if codePlain != 0 {
		t.Fatalf("copy --no-keep-empty-dirs exited %d: %s", codePlain, rawPlain)
	}
	assertPathExists(t, filepath.Join(dstPlainSkip, "src", "main.go"), false)
	assertPathMissing(t, filepath.Join(dstPlainSkip, "empty-top"))
	assertPathMissing(t, filepath.Join(dstPlainSkip, "empty-parent"))
	assertPathMissing(t, filepath.Join(dstPlainSkip, "src", "empty-nested"))
}

func TestCopyReplace_EmptyFoldersOnlyTreeCreatesAndUndoesCleanly(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := filepath.Join(work, "empty-only-src")
	if err := os.MkdirAll(filepath.Join(src, "alpha", "beta"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "gamma"), 0o755); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(work, "empty-only-dst")
	ans, raw, code := runJSONDispatch(t, "copy", src, dst, "replace", "--json")
	if code != 0 {
		t.Fatalf("copy replace empty-only exited %d: %s", code, raw)
	}
	assertPathExists(t, filepath.Join(dst, "alpha", "beta"), true)
	assertPathExists(t, filepath.Join(dst, "gamma"), true)
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected undoable run for empty-only copy replace: %s", raw)
	}
	_, undoRaw, undoCode := runJSONDispatch(t, "undo", strconv.FormatInt(ans.Undo.RunID, 10), "--json")
	if undoCode != 0 {
		t.Fatalf("undo empty-only copy replace exited %d: %s", undoCode, undoRaw)
	}
	assertPathMissing(t, filepath.Join(dst, "alpha", "beta"))
	assertPathMissing(t, filepath.Join(dst, "gamma"))
}

func TestCopy_ExcludeDirAndExcludeFile_ReportsCountsAndPreservesSafety(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := buildFilterTestProjectTree(t)

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"plain copy", []string{"copy", src, filepath.Join(work, "dst-plain"), "--exclude-dir", "build", "--exclude-file", "*.jks", "--exclude-file", "*.tmp", "--json"}},
		{"fastcopy", []string{"fastcopy", src, filepath.Join(work, "dst-fast"), "--exclude-dir", "build", "--exclude-file", "*.jks", "--exclude-file", "*.tmp", "--json"}},
		{"copy replace", []string{"copy", src, filepath.Join(work, "dst-rep"), "replace", "--exclude-dir", "build", "--exclude-file", "*.jks", "--exclude-file", "*.tmp", "--json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := tc.args[2]
			ans, raw, code := runJSONDispatch(t, tc.args...)
			if code != 0 {
				t.Fatalf("%s exited %d: %s", tc.name, code, raw)
			}
			// Kept files & empty subfolders arrive.
			assertPathExists(t, filepath.Join(dst, "README.md"), false)
			assertPathExists(t, filepath.Join(dst, "src", "main.go"), false)
			assertPathExists(t, filepath.Join(dst, "empty-top"), true)
			assertPathExists(t, filepath.Join(dst, "empty-parent", "empty-child"), true)
			// Excluded directories (`build` and `app/build`) and files (`*.jks`, `*.tmp`) stay absent.
			assertPathMissing(t, filepath.Join(dst, "build"))
			assertPathMissing(t, filepath.Join(dst, "app", "build"))
			assertPathMissing(t, filepath.Join(dst, "src", "signing.jks"))
			assertPathMissing(t, filepath.Join(dst, "nested", "keys", "prod.JKS"))
			assertPathMissing(t, filepath.Join(dst, "docs", "notes.tmp"))

			// Numbers: 2 copied files (README.md, src/main.go), 2 excluded dirs (build, app/build), 3 excluded files (2 jks, 1 tmp).
			if got := jsonFloat64(ans.Numbers, "copiedFiles"); got != 2 {
				t.Errorf("copiedFiles=%v, want 2 (%s)", got, raw)
			}
			if got := jsonFloat64(ans.Numbers, "excludedDirs"); got != 2 {
				t.Errorf("excludedDirs=%v, want 2 (%s)", got, raw)
			}
			if got := jsonFloat64(ans.Numbers, "excludedFiles"); got != 3 {
				t.Errorf("excludedFiles=%v, want 3 (%s)", got, raw)
			}
			if got := jsonFloat64(ans.Numbers, "excludedEntries"); got != 5 {
				t.Errorf("excludedEntries=%v, want 5 (%s)", got, raw)
			}

			// Per-rule breakdown in data.excludedByRule.
			rulesRaw, ok := ans.Data["excludedByRule"].([]interface{})
			if !ok || len(rulesRaw) != 3 {
				t.Fatalf("data.excludedByRule=%#v, want 3 rules (%s)", ans.Data["excludedByRule"], raw)
			}
			wantCounts := map[string]float64{
				"dir:build":  2,
				"file:*.jks": 2,
				"file:*.tmp": 1,
			}
			for _, item := range rulesRaw {
				m, _ := item.(map[string]interface{})
				k := m["kind"].(string) + ":" + m["rule"].(string)
				if got := m["matched"].(float64); got != wantCounts[k] {
					t.Errorf("rule %s matched=%v, want %v (%s)", k, got, wantCounts[k], raw)
				}
			}

			// compare remains unchanged and reports the excluded files as onlyInSource differences.
			cmpAns, cmpRaw, cmpCode := runJSONDispatch(t, "compare", src, dst, "--strict", "--json")
			if cmpCode != 1 {
				t.Fatalf("compare strict against excluded copy exited %d, want 1 (%s)", cmpCode, cmpRaw)
			}
			if got := jsonFloat64(cmpAns.Numbers, "onlyInSource"); got != 6 {
				t.Errorf("compare onlyInSource=%v, want 6 excluded files (%s)", got, cmpRaw)
			}
		})
	}
}

func TestCopy_ExcludeDryRunAndGuardrail(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := buildFilterTestProjectTree(t)
	dst := filepath.Join(work, "dst-dry")

	ans, raw, code := runJSONDispatch(t, "copy", src, dst, "--dry-run", "--exclude-dir", "build", "--exclude-file", "*.jks", "--exclude-file", "*.tmp", "--json")
	if code != 0 {
		t.Fatalf("dry-run exited %d: %s", code, raw)
	}
	assertPathMissing(t, dst)
	if got := jsonFloat64(ans.Numbers, "plannedFiles"); got != 2 {
		t.Errorf("dry-run plannedFiles=%v, want 2 (%s)", got, raw)
	}
	if got := jsonFloat64(ans.Numbers, "excludedEntries"); got != 5 {
		t.Errorf("dry-run excludedEntries=%v, want 5 (%s)", got, raw)
	}
	if keep, _ := ans.Data["keepEmptyDirs"].(bool); !keep {
		t.Errorf("dry-run data.keepEmptyDirs=%v, want true (%s)", ans.Data["keepEmptyDirs"], raw)
	}

	// Guardrail --max-files=2 must succeed when excludes bring the source down to 2 files.
	dstGuard := filepath.Join(work, "dst-guard")
	_, gRaw, gCode := runJSONDispatch(t, "copy", src, dstGuard, "--max-files", "2", "--exclude-dir", "build", "--exclude-file", "*.jks", "--exclude-file", "*.tmp", "--json")
	if gCode != 0 {
		t.Fatalf("copy with --max-files 2 and excludes exited %d, want 0 (%s)", gCode, gRaw)
	}
}

func TestCopy_ExcludeBatchLinesDoNotLeakFlags(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := buildFilterTestProjectTree(t)
	dstFiltered := filepath.Join(work, "batch-filtered")
	dstFull := filepath.Join(work, "batch-full")
	lstPath := filepath.Join(work, "copy-filter.lst")
	lst := strings.Join([]string{
		"copy " + src + " " + dstFiltered + " --no-keep-empty-dirs --exclude-dir build --exclude-file *.jks",
		"copy " + src + " " + dstFull + " replace",
	}, "\r\n")
	if err := os.WriteFile(lstPath, []byte(lst), 0o644); err != nil {
		t.Fatal(err)
	}

	_, raw, code := runJSONDispatch(t, "from", lstPath, "--json")
	if code != 0 {
		t.Fatalf("from batch exited %d: %s", code, raw)
	}
	// Line 1 excluded build, *.jks, and empty dirs.
	assertPathMissing(t, filepath.Join(dstFiltered, "build"))
	assertPathMissing(t, filepath.Join(dstFiltered, "src", "signing.jks"))
	assertPathMissing(t, filepath.Join(dstFiltered, "empty-top"))
	// Line 2 must NOT inherit any of line 1's flags.
	assertPathExists(t, filepath.Join(dstFull, "build", "out.exe"), false)
	assertPathExists(t, filepath.Join(dstFull, "src", "signing.jks"), false)
	assertPathExists(t, filepath.Join(dstFull, "empty-top"), true)
	assertPathExists(t, filepath.Join(dstFull, "empty-parent", "empty-child"), true)
}

func TestExcludeFilter_GlobstarAndKeepDirMatching(t *testing.T) {
	// Relative-path ** globs on --exclude-dir and --exclude-file.
	f := newCopyExcludeFilter()
	for _, pat := range []string{"**/build", "a/**/out", "docs/**", "backup[1]"} {
		if err := f.addDir("--exclude-dir", pat); err != nil {
			t.Fatalf("addDir(%q): %v", pat, err)
		}
	}
	if err := f.addFile("--exclude-file", "**/*.tmp"); err != nil {
		t.Fatalf("addFile: %v", err)
	}

	dirCases := []struct {
		base, rel string
		want      bool
	}{
		{"build", "build", true},
		{"build", "app/build", true},
		{"build", "modules/player/build", true},
		{"sub", "build/sub", false},
		{"out", "a/out", true},
		{"out", "a/x/y/out", true},
		{"out", "b/out", false},
		{"docs", "docs", false},
		{"gen", "docs/gen", true},
		{"deep", "docs/a/b/deep", true},
		{"Backup[1]", "Backup[1]", true},
		{"backup1", "nested/backup1", true},
		{"build", ".", false},
	}
	for _, tc := range dirCases {
		if got := f.matchesDir(tc.base, tc.rel); got != tc.want {
			t.Errorf("matchesDir(%q, %q) = %v, want %v", tc.base, tc.rel, got, tc.want)
		}
	}
	for _, tc := range []struct {
		base, rel string
		want      bool
	}{
		{"a.tmp", "a.tmp", true},
		{"b.TMP", "x/y/b.TMP", true},
		{"c.txt", "x/y/c.txt", false},
	} {
		if got := f.matchesFile(tc.base, tc.rel); got != tc.want {
			t.Errorf("matchesFile(%q, %q) = %v, want %v", tc.base, tc.rel, got, tc.want)
		}
	}

	// --keep-dir plain name vs slash / ** globs.
	for _, tc := range []struct {
		name    string
		keep    string
		kept    []string
		dropped []string
	}{
		{
			name:    "plain folder name src",
			keep:    "src",
			kept:    []string{"src/build", "app/src/main/java/com/sza/build", "app/src/test/bin"},
			dropped: []string{"build", "app/build", "my-src/build"},
		},
		{
			name:    "globstar **/src/**",
			keep:    "**/src/**",
			kept:    []string{"src/build", "app/src/build", "app/src/main/java/com/sza/build"},
			dropped: []string{"build", "app/build", "modules/core/bin"},
		},
		{
			name:    "anchored src/**",
			keep:    "src/**",
			kept:    []string{"src/build", "src/main/java/bin"},
			dropped: []string{"build", "app/src/build"},
		},
		{
			name:    "specific path app/src",
			keep:    "app/src",
			kept:    []string{"app/src/main/java/build", "app/src/bin"},
			dropped: []string{"build", "app/build", "tools/src/build"},
		},
		{
			name:    "single-star */src",
			keep:    "*/src",
			kept:    []string{"app/src/build", "core/src/main/bin"},
			dropped: []string{"src/build", "a/b/src/build", "app/build"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kf := newCopyExcludeFilter()
			for _, ex := range []string{"build", "bin"} {
				if err := kf.addDir("--exclude-dir", ex); err != nil {
					t.Fatal(err)
				}
			}
			if err := kf.addKeepDir("--keep-dir", tc.keep); err != nil {
				t.Fatal(err)
			}
			for _, rel := range tc.kept {
				base := rel
				if idx := strings.LastIndex(rel, "/"); idx >= 0 {
					base = rel[idx+1:]
				}
				if kf.matchesDir(base, rel) {
					t.Errorf("keep=%q: expected %q to be kept, but it was excluded", tc.keep, rel)
				}
			}
			for _, rel := range tc.dropped {
				base := rel
				if idx := strings.LastIndex(rel, "/"); idx >= 0 {
					base = rel[idx+1:]
				}
				if !kf.matchesDir(base, rel) {
					t.Errorf("keep=%q: expected %q to be excluded, but it was kept", tc.keep, rel)
				}
			}
		})
	}

	// Validation: bad --keep-dir patterns must fail with exit code 10.
	saved := snapshotCopyFlags()
	t.Cleanup(func() { restoreCopyFlags(saved) })
	for _, bad := range [][]string{
		{"--keep-dir"},
		{"--keep-dir", ""},
		{"--keep-dir", "   "},
		{"--keep-dir", "./"},
		{"--keep-dir", "[bad"},
		{"--keep-dir", "src/[bad/**"},
		{"--exclude-dir", "**/[bad"},
	} {
		err := parseCopyFlags("copy", bad)
		if err == nil {
			t.Errorf("parseCopyFlags(%v) unexpectedly succeeded", bad)
			continue
		}
		if code := failureExitCode(err); code != 10 {
			t.Errorf("parseCopyFlags(%v) exit=%d, want 10 (err=%v)", bad, code, err)
		}
	}

	// --keep-dir alone must not activate exclude tracking or emit bogus counts.
	if err := parseCopyFlags("copy", []string{"--keep-dir", "src"}); err != nil {
		t.Fatalf("parseCopyFlags(--keep-dir src): %v", err)
	}
	if tracker := newCopyExcludeTracker(copyExcludes); tracker.active() {
		t.Fatal("tracker should not be active when only --keep-dir is configured")
	}
}

func buildGradleKeepDirTree(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "gradle-proj")
	files := map[string]string{
		"settings.gradle.kts":                                                             "MARKER root settings\n",
		filepath.Join("build", "out.bin"):                                                 "MARKER root build output\n",
		filepath.Join("build", "src", "generated.kt"):                                     "MARKER generated inside pruned build\n",
		filepath.Join(".gradle", "cache.lock"):                                            "MARKER gradle cache\n",
		filepath.Join("app", "build", "debug.apk"):                                        "MARKER module build output\n",
		filepath.Join("app", ".kotlin", "sessions.bin"):                                   "MARKER kotlin cache\n",
		filepath.Join("app", ".cxx", "cmake.log"):                                         "MARKER cxx output\n",
		filepath.Join("app", "bin", "tool.exe"):                                           "MARKER module bin output\n",
		filepath.Join("app", "src", "main", "java", "com", "sza", "build", "Builder.kt"):  "MARKER source package build\n",
		filepath.Join("app", "src", "main", "java", "com", "sza", "bin", "Binary.kt"):     "MARKER source package bin\n",
		filepath.Join("app", "src", "main", "java", "com", "sza", "build", "scratch.tmp"): "MARKER excluded temp inside kept dir\n",
		filepath.Join("src", "build", "RootSrcBuild.kt"):                                  "MARKER top src build package\n",
	}
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestKeepDir_GradleTreeAcrossListFindTextAndCopy(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := buildGradleKeepDirTree(t)

	commonExcludes := []string{
		"--exclude-dir", "build",
		"--exclude-dir", ".gradle",
		"--exclude-dir", ".kotlin",
		"--exclude-dir", ".cxx",
		"--exclude-dir", "bin",
		"--exclude-file", "*.tmp",
	}
	wantFiles := []string{
		"app/src/main/java/com/sza/bin/Binary.kt",
		"app/src/main/java/com/sza/build/Builder.kt",
		"settings.gradle.kts",
		"src/build/RootSrcBuild.kt",
	}

	// 1. filedo list with --keep-dir src AND with --keep-dir **/src/**
	for _, keepSpec := range []string{"src", "**/src/**"} {
		t.Run("list keep="+keepSpec, func(t *testing.T) {
			args := append([]string{"list", src}, commonExcludes...)
			args = append(args, "--keep-dir", keepSpec, "--sort", "name", "--json")
			ans, raw, code := runJSONDispatch(t, args...)
			if code != 0 {
				t.Fatalf("list exited %d: %s", code, raw)
			}
			rawFiles, ok := ans.Data["files"].([]interface{})
			if !ok {
				t.Fatalf("list missing data.files: %s", raw)
			}
			var got []string
			for _, item := range rawFiles {
				m, _ := item.(map[string]interface{})
				got = append(got, m["path"].(string))
			}
			if strings.Join(got, "|") != strings.Join(wantFiles, "|") {
				t.Fatalf("list paths = %v, want %v (%s)", got, wantFiles, raw)
			}
		})
	}

	// 2. filedo find-text with --keep-dir src
	t.Run("find-text", func(t *testing.T) {
		args := append([]string{"find-text", src, "--pattern", "MARKER", "--files-only"}, commonExcludes...)
		args = append(args, "--keep-dir", "src", "--json")
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 0 {
			t.Fatalf("find-text exited %d: %s", code, raw)
		}
		if got := jsonFloat64(ans.Numbers, "matchedFiles"); got != float64(len(wantFiles)) {
			t.Fatalf("find-text matchedFiles=%v, want %d (%s)", got, len(wantFiles), raw)
		}
		for _, mustHave := range []string{"Builder.kt", "Binary.kt", "RootSrcBuild.kt", "settings.gradle.kts"} {
			if !strings.Contains(raw, mustHave) {
				t.Errorf("find-text output missing %q: %s", mustHave, raw)
			}
		}
		for _, mustSkip := range []string{"out.bin", "generated.kt", "debug.apk", "sessions.bin", "cmake.log", "tool.exe", "scratch.tmp"} {
			if strings.Contains(raw, mustSkip) {
				t.Errorf("find-text output unexpectedly included %q: %s", mustSkip, raw)
			}
		}
	})

	// 3. filedo copy and fastcopy with --keep-dir src (and --dry-run)
	for _, verb := range []string{"copy", "fastcopy"} {
		t.Run(verb, func(t *testing.T) {
			dst := filepath.Join(work, "dst-"+verb)
			args := append([]string{verb, src, dst}, commonExcludes...)
			args = append(args, "--keep-dir", "src", "--json")
			ans, raw, code := runJSONDispatch(t, args...)
			if code != 0 {
				t.Fatalf("%s exited %d: %s", verb, code, raw)
			}
			if got := jsonFloat64(ans.Numbers, "copiedFiles"); got != float64(len(wantFiles)) {
				t.Errorf("%s copiedFiles=%v, want %d (%s)", verb, got, len(wantFiles), raw)
			}
			// 6 excluded dirs: build, .gradle, app/build, app/.kotlin, app/.cxx, app/bin
			if got := jsonFloat64(ans.Numbers, "excludedDirs"); got != 6 {
				t.Errorf("%s excludedDirs=%v, want 6 (%s)", verb, got, raw)
			}
			// 1 excluded file inside kept dir: scratch.tmp
			if got := jsonFloat64(ans.Numbers, "excludedFiles"); got != 1 {
				t.Errorf("%s excludedFiles=%v, want 1 (%s)", verb, got, raw)
			}
			assertPathExists(t, filepath.Join(dst, "settings.gradle.kts"), false)
			assertPathExists(t, filepath.Join(dst, "app", "src", "main", "java", "com", "sza", "build", "Builder.kt"), false)
			assertPathExists(t, filepath.Join(dst, "app", "src", "main", "java", "com", "sza", "bin", "Binary.kt"), false)
			assertPathExists(t, filepath.Join(dst, "src", "build", "RootSrcBuild.kt"), false)
			assertPathMissing(t, filepath.Join(dst, "build"))
			assertPathMissing(t, filepath.Join(dst, ".gradle"))
			assertPathMissing(t, filepath.Join(dst, "app", "build"))
			assertPathMissing(t, filepath.Join(dst, "app", ".kotlin"))
			assertPathMissing(t, filepath.Join(dst, "app", ".cxx"))
			assertPathMissing(t, filepath.Join(dst, "app", "bin"))
			assertPathMissing(t, filepath.Join(dst, "app", "src", "main", "java", "com", "sza", "build", "scratch.tmp"))
		})
	}

	// 4. dry-run plan records keepDir option and matches file count
	t.Run("copy dry-run plan", func(t *testing.T) {
		dst := filepath.Join(work, "dst-dry-keep")
		planPath := filepath.Join(work, "keep-plan.json")
		args := append([]string{"copy", src, dst, "--dry-run", "--plan-out", planPath}, commonExcludes...)
		args = append(args, "--keep-dir", "src", "--json")
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 0 {
			t.Fatalf("dry-run exited %d: %s", code, raw)
		}
		if got := jsonFloat64(ans.Numbers, "plannedFiles"); got != float64(len(wantFiles)) {
			t.Errorf("dry-run plannedFiles=%v, want %d (%s)", got, len(wantFiles), raw)
		}
		planBytes, err := os.ReadFile(planPath)
		if err != nil {
			t.Fatalf("read plan: %v", err)
		}
		if !strings.Contains(string(planBytes), `"keepDir"`) {
			t.Errorf("plan JSON missing keepDir: %s", string(planBytes))
		}
	})

	// 5. Invalid --keep-dir on list and find-text returns exit 10
	for _, cmd := range [][]string{
		{"list", src, "--keep-dir", "[bad", "--json"},
		{"find-text", src, "--pattern", "MARKER", "--keep-dir", "", "--json"},
	} {
		_, raw, code := runJSONDispatch(t, cmd...)
		if code != 10 {
			t.Errorf("%v exited %d, want 10 (%s)", cmd, code, raw)
		}
	}
}
