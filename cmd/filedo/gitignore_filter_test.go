//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGitignoreParserAndMatcher(t *testing.T) {
	dir := t.TempDir()
	// Verify syntax features: BOM, CRLF, blanks, comments, escapes, trailing spaces,
	// negation, dir-only, anchored vs unanchored, *, ?, [...], [!...] / [^...], **,
	// and case-insensitivity on Windows.
	content := strings.Join([]string{
		"\xEF\xBB\xBF# comment line",
		"",
		"   ",
		`\#hash.txt`,
		`\!bang.txt`,
		`trail\   `,
		`bs\\ `,
		"!",
		"/",
		"*.log",
		"!important.log",
		"BUILD/",
		"!BUILD/keep.txt",
		"cache/*",
		"!cache/keep.txt",
		"/rootonly.txt",
		"doc/frotz",
		"**/gen/*.go",
		"deep/**/skip.txt",
		"drop/**",
		"!drop/save.txt",
		"file?.txt",
		"item[0-9].dat",
		"char[!a-c].dat",
		"alt[^0-9].dat",
		"unclosed[a.txt",
		"a**b.txt",
	}, "\r\n")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gi := newGitignoreStack(dir)
	cases := []struct {
		rel   string
		isDir bool
		want  bool
	}{
		{"", true, false},
		{".", true, false},
		{"#hash.txt", false, true},
		{"!bang.txt", false, true},
		{"trail ", false, true},
		{"trail", false, false},
		{`bs\ `, false, false},
		{"app.log", false, true},
		{"SUB/APP.LOG", false, true},
		{"important.log", false, false},
		{"build", true, true},
		{"BUILD", false, false},
		{"build/keep.txt", false, true}, // cannot re-include inside ignored dir
		{"cache", true, false},
		{"cache/tmp.bin", false, true},
		{"cache/keep.txt", false, false}, // cache itself is not ignored
		{"rootonly.txt", false, true},
		{"sub/rootonly.txt", false, false},
		{"doc/frotz", false, true},
		{"x/doc/frotz", false, false},
		{"gen/a.go", false, true},
		{"pkg/sub/gen/a.GO", false, true},
		{"deep/skip.txt", false, true},
		{"deep/x/y/skip.txt", false, true},
		{"drop", true, false},
		{"drop/a.txt", false, true},
		{"drop/save.txt", false, false},
		{"file1.txt", false, true},
		{"file12.txt", false, false},
		{"item5.dat", false, true},
		{"itemx.dat", false, false},
		{"chara.dat", false, false},
		{"chard.dat", false, true},
		{"alt5.dat", false, false},
		{"altz.dat", false, true},
		{"unclosed[a.txt", false, true},
		{"aXXb.txt", false, true},
		{"a/b.txt", false, false},
	}
	for _, tc := range cases {
		base := tc.rel
		if idx := strings.LastIndexByte(base, '/'); idx >= 0 {
			base = base[idx+1:]
		}
		if got := gi.ignoredPath(tc.rel, tc.isDir); got != tc.want {
			t.Errorf("ignoredPath(%q, dir=%v) = %v, want %v", tc.rel, tc.isDir, got, tc.want)
		}
	}

	// Escaped backslash followed by an unescaped trailing space trims only the space.
	bsRule, ok := parseGitignoreLine(`bs\\ `)
	if !ok || !matchGitignoreSegment(bsRule.rawPat, `bs\`) || matchGitignoreSegment(bsRule.rawPat, `bs\ `) {
		t.Fatalf("escaped backslash + trailing space rule failed: ok=%v rule=%+v", ok, bsRule)
	}

	// Stack immutability: pushing onto parent never affects parent or sibling.
	r1, _ := parseGitignoreLine("*.one")
	r2, _ := parseGitignoreLine("*.two")
	parent := &gitignoreStack{layers: make([]gitignoreLayer, 0, 4)}
	childA := parent.push("a", []gitignoreRule{r1})
	childB := parent.push("b", []gitignoreRule{r2})
	if parent.isIgnored("x.one", "a/x.one", false) {
		t.Fatal("parent mutated by childA.push")
	}
	if childA.isIgnored("x.two", "b/x.two", false) || childB.isIgnored("x.one", "a/x.one", false) {
		t.Fatal("sibling stacks leaked rules")
	}
}

func TestGitignore_FindTextListAncestorExcludeNestedAndParallelDeterminism(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	repo := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Use a gitdir pointer file to verify both .git file handling and info/exclude precedence.
	gitMeta := filepath.Join(t.TempDir(), "gitmeta")
	write(".git", "gitdir: "+gitMeta+"\n")
	if err := os.MkdirAll(filepath.Join(gitMeta, "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitMeta, "info", "exclude"), []byte("*.local\noverride.local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	write(".gitignore", strings.Join([]string{
		"*.log",
		"!keep.log",
		"!override.local",
		"ignored_dir/",
		"!ignored_dir/inside.txt",
		"sub/",
	}, "\n"))
	write("keep.txt", "needle root keep")
	write("keep.log", "needle root keep log")
	write("drop.log", "needle root drop log")
	write("secret.local", "needle exclude local")
	write("override.local", "needle override local")
	write("ignored_dir/inside.txt", "needle inside ignored")

	// Ancestor target root ("sub") must NEVER be ignored even though repo/.gitignore has "sub/".
	write("sub/pkg/ok.txt", "needle sub ok")
	write("sub/pkg/drop.log", "needle sub drop")
	write("sub/pkg/.gitignore", "keep.log\n*.pkgdrop\n")
	write("sub/pkg/keep.log", "needle sub keep log overridden")
	write("sub/pkg/x.pkgdrop", "needle sub pkgdrop")

	// 16 sibling dirs with alternating nested .gitignore rules for parallel walk determinism.
	var wantParallel []string
	for i := 0; i < 16; i++ {
		d := fmt.Sprintf("par/d%02d", i)
		if i%2 == 0 {
			write(d+"/.gitignore", "skip.txt\n")
			write(d+"/skip.txt", "needle skipped")
			write(d+"/take.txt", "needle taken")
			wantParallel = append(wantParallel, d+"/take.txt")
		} else {
			write(d+"/skip.txt", "needle taken")
			wantParallel = append(wantParallel, d+"/skip.txt")
		}
	}
	slices.Sort(wantParallel)

	// Default (without --gitignore) still sees ignored files.
	ansDef, rawDef, codeDef := runJSONDispatch(t, "find-text", repo, "--pattern", "needle", "--files-only", "--json")
	if codeDef != 0 {
		t.Fatalf("default find-text: code=%d raw=%s", codeDef, rawDef)
	}
	if !strings.Contains(rawDef, "drop.log") || !strings.Contains(rawDef, "inside.txt") {
		t.Fatalf("default find-text unexpectedly hid ignored files: %s", rawDef)
	}
	_ = ansDef

	// find-text --gitignore on explicit target sub/pkg: ancestor rules apply, nested rules override, target root is never ignored.
	ansSub, rawSub, codeSub := runJSONDispatch(t, "find-text", filepath.Join(repo, "sub", "pkg"), "--gitignore", "--pattern", "needle", "--files-only", "--json")
	if codeSub != 0 {
		t.Fatalf("find-text sub/pkg --gitignore: code=%d raw=%s", codeSub, rawSub)
	}
	var gotSub []string
	for _, f := range ansSub.Data["files"].([]interface{}) {
		gotSub = append(gotSub, filepath.Base(f.(string)))
	}
	slices.Sort(gotSub)
	if !slices.Equal(gotSub, []string{"ok.txt"}) {
		t.Fatalf("sub/pkg --gitignore got %v, want [ok.txt] raw=%s", gotSub, rawSub)
	}

	// find-text --gitignore on repo root honors info/exclude, negation precedence, and skips ignored_dir and sub.
	ansRoot, rawRoot, codeRoot := runJSONDispatch(t, "find-text", repo, "--gitignore", "--pattern", "needle", "--files-only", "--json")
	if codeRoot != 0 {
		t.Fatalf("find-text repo --gitignore: code=%d raw=%s", codeRoot, rawRoot)
	}
	var gotRoot []string
	for _, f := range ansRoot.Data["files"].([]interface{}) {
		rel, _ := filepath.Rel(repo, f.(string))
		gotRoot = append(gotRoot, filepath.ToSlash(rel))
	}
	slices.Sort(gotRoot)
	wantRoot := append([]string{"keep.log", "keep.txt", "override.local"}, wantParallel...)
	slices.Sort(wantRoot)
	if !slices.Equal(gotRoot, wantRoot) {
		t.Fatalf("find-text repo --gitignore:\n got: %v\nwant: %v", gotRoot, wantRoot)
	}

	// Parallel walk determinism: 5 repeated runs produce identical sorted files.
	for run := 0; run < 5; run++ {
		parDir := filepath.Join(repo, "par")
		ansP, rawP, codeP := runJSONDispatch(t, "find-text", parDir, "-gitignore", "--pattern", "needle", "--files-only", "--json")
		if codeP != 0 {
			t.Fatalf("par run %d: code=%d raw=%s", run, codeP, rawP)
		}
		var gotP []string
		for _, f := range ansP.Data["files"].([]interface{}) {
			rel, _ := filepath.Rel(repo, f.(string))
			gotP = append(gotP, filepath.ToSlash(rel))
		}
		slices.Sort(gotP)
		if !slices.Equal(gotP, wantParallel) {
			t.Fatalf("par run %d mismatch:\n got: %v\nwant: %v", run, gotP, wantParallel)
		}
	}

	// list: indexCanList returns false when gitignore is true.
	if indexCanList(&listOpts{gitignore: true}) {
		t.Fatal("indexCanList returned true for --gitignore")
	}

	// list --gitignore skips .git, ignored dirs, ignored files, and honors .git/info/exclude + nested .gitignore.
	ansList, rawList, codeList := runJSONDispatch(t, "list", repo, "--gitignore", "--json")
	if codeList != 0 {
		t.Fatalf("list --gitignore: code=%d raw=%s", codeList, rawList)
	}
	if ansList.Data["answeredBy"] != "walk" {
		t.Fatalf("list --gitignore answeredBy=%v, want walk", ansList.Data["answeredBy"])
	}
	var gotList []string
	for _, f := range ansList.Data["files"].([]interface{}) {
		gotList = append(gotList, f.(map[string]interface{})["path"].(string))
	}
	slices.Sort(gotList)
	if slices.Contains(gotList, "drop.log") || slices.Contains(gotList, "secret.local") || slices.Contains(gotList, "ignored_dir/inside.txt") {
		t.Fatalf("list --gitignore leaked ignored files: %v", gotList)
	}
	for _, f := range gotList {
		if strings.HasPrefix(strings.ToLower(f), ".git/") {
			t.Fatalf("list --gitignore leaked .git entry: %v", gotList)
		}
	}
	for _, want := range []string{"keep.log", "keep.txt", "override.local"} {
		if !slices.Contains(gotList, want) {
			t.Fatalf("list --gitignore missing %q in %v", want, gotList)
		}
	}

	// list --queries-from supports "gitignore": true and false overriding base --gitignore.
	manifest := filepath.Join(t.TempDir(), "queries.json")
	manifestJSON := fmt.Sprintf(`{"queries":[{"id":"on","path":%q,"gitignore":true},{"id":"off","path":%q,"gitignore":false}]}`,
		repo, repo)
	if err := os.WriteFile(manifest, []byte(manifestJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	ansQ, rawQ, codeQ := runJSONDispatch(t, "list", "--queries-from", manifest, "--gitignore", "--json")
	if codeQ != 0 {
		t.Fatalf("list --queries-from: code=%d raw=%s", codeQ, rawQ)
	}
	qs := ansQ.Data["queries"].([]interface{})
	onFiles := qs[0].(map[string]interface{})["files"].([]interface{})
	offFiles := qs[1].(map[string]interface{})["files"].([]interface{})
	if len(onFiles) >= len(offFiles) {
		t.Fatalf("queries-from gitignore override failed: on=%d off=%d", len(onFiles), len(offFiles))
	}
}
