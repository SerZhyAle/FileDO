package backupset

import (
	"testing"
)

func TestExcludePathRootAnchoredVsNestedAndAbsolute(t *testing.T) {
	rootA := Item{Kind: ItemKindDir, Path: `C:\work\projA`, Label: "projA"}
	rootB := Item{Kind: ItemKindDir, Path: `C:\work\projB`, Label: "projB"}

	m, err := NewExcludeMatcher([]ExcludeRule{
		{Kind: ExcludeKindPath, Pattern: "state"},
		{Kind: ExcludeKindPath, Pattern: `c:/work/projB/cache/`},
		{Kind: ExcludeKindPath, Pattern: "tmp", Item: "projA"},
	})
	if err != nil {
		t.Fatalf("NewExcludeMatcher error: %v", err)
	}
	tr := NewExcludeTracker(m)

	cases := []struct {
		name string
		item Item
		full string
		rel  string
		dir  bool
		want bool
	}{
		{"top state dir excluded", rootA, `C:\work\projA\state`, "state", true, true},
		{"top state child excluded", rootA, `C:\work\projA\state\db.json`, "state/db.json", false, true},
		{"nested state dir kept", rootA, `C:\work\projA\sub\state`, "sub/state", true, false},
		{"nested state child kept", rootA, `C:\work\projA\sub\state\db.json`, "sub/state/db.json", false, false},
		{"prefix collision state2 kept", rootA, `C:\work\projA\state2`, "state2", true, false},
		{"abs exclude matches case-insensitive", rootB, `C:\Work\ProjB\Cache`, "Cache", true, true},
		{"abs exclude matches subtree", rootB, `C:\work\projB\cache\a.bin`, "cache/a.bin", false, true},
		{"abs exclude does not match projA", rootA, `C:\work\projA\cache`, "cache", true, false},
		{"scoped tmp excluded in projA", rootA, `C:\work\projA\tmp`, "tmp", true, true},
		{"scoped tmp kept in projB", rootB, `C:\work\projB\tmp`, "tmp", true, false},
		{"root never excluded by rel rule", rootA, `C:\work\projA`, "", true, false},
	}
	for _, tc := range cases {
		_, got := tr.Match(tc.item, tc.full, tc.rel, tc.dir)
		if got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}

	if got := tr.Total(); got != 5 {
		t.Fatalf("Total() = %d, want 5", got)
	}
	counts := tr.Counts()
	if len(counts) != 3 || counts[0].Matched != 2 || counts[1].Matched != 2 || counts[2].Matched != 1 {
		t.Fatalf("unexpected counts: %+v", counts)
	}
}

func TestExcludeDirAndFileGlobSemantics(t *testing.T) {
	root := Item{Kind: ItemKindDir, Path: `C:\work\app`, Label: "app"}
	fileItem := Item{Kind: ItemKindFile, Path: `C:\work\app\debug.log`}

	m, err := NewExcludeMatcher([]ExcludeRule{
		{Kind: ExcludeKindDir, Pattern: "node_modules"},
		{Kind: ExcludeKindDir, Pattern: `build\out`},
		{Kind: ExcludeKindFile, Pattern: "*.tmp"},
		{Kind: ExcludeKindFile, Pattern: "logs/*.log"},
		{Kind: ExcludeKindFile, Pattern: "*.log", Item: `c:\work\app\debug.log`},
	})
	if err != nil {
		t.Fatalf("NewExcludeMatcher error: %v", err)
	}

	cases := []struct {
		name string
		item Item
		full string
		rel  string
		dir  bool
		want bool
	}{
		{"basename dir matches nested", root, `C:\work\app\web\Node_Modules`, "web/Node_Modules", true, true},
		{"dir rule ignores file", root, `C:\work\app\node_modules`, "node_modules", false, false},
		{"slash dir matches exact rel", root, `C:\work\app\build\out`, "build/out", true, true},
		{"slash dir ignores deeper rel", root, `C:\work\app\x\build\out`, "x/build/out", true, false},
		{"basename file glob matches nested", root, `C:\work\app\sub\foo.TMP`, "sub/foo.TMP", false, true},
		{"file rule ignores dir", root, `C:\work\app\dir.tmp`, "dir.tmp", true, false},
		{"slash file glob matches rel", root, `C:\work\app\logs\a.log`, "logs/a.log", false, true},
		{"slash file glob ignores wrong folder", root, `C:\work\app\other\a.log`, "other/a.log", false, false},
		{"path-scoped direct file glob", fileItem, `C:\work\app\debug.log`, "", false, true},
		{"path-scoped rule ignores root dir item", root, `C:\work\app\debug.log`, "debug.log", false, false},
	}
	for _, tc := range cases {
		got := m.Match(tc.item, tc.full, tc.rel, tc.dir)
		if got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
