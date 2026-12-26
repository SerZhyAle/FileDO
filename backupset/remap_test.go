package backupset

import (
	"path/filepath"
	"strings"
	"testing"
)

func testManifest(items ...ManifestItem) *Manifest {
	return &Manifest{
		SchemaVersion:     ManifestSchemaVersion,
		Format:            ManifestFormat,
		SetName:           "work",
		SourceHost:        "OLD-PC",
		SourceUser:        "alice",
		SourceUserProfile: `C:\Users\alice`,
		Items:             items,
	}
}

func TestResolveTargets_UserDriveAndPrefixRemap(t *testing.T) {
	curProfile := `D:\Profiles\current`
	t.Setenv("USERPROFILE", curProfile)

	m := testManifest(
		ManifestItem{
			ID:           "01_docs",
			Kind:         ItemKindDir,
			OriginalPath: `C:\Users\alice\Documents`,
			PortablePath: `{USERPROFILE}\Documents`,
			ZipPrefix:    "01_docs/",
			Files:        2,
			Bytes:        100,
		},
		ManifestItem{
			ID:           "02_local",
			Kind:         ItemKindDir,
			OriginalPath: `C:\Users\alice\AppData\Local\MyApp`,
			PortablePath: `{LOCALAPPDATA}\MyApp`,
			ZipPrefix:    "02_local/",
		},
		ManifestItem{
			ID:           "03_roaming",
			Kind:         ItemKindDir,
			OriginalPath: `C:\Users\alice\AppData\Roaming\Tool`,
			PortablePath: `{APPDATA}\Tool`,
			ZipPrefix:    "03_roaming/",
		},
		ManifestItem{
			ID:           "04_proj",
			Kind:         ItemKindDir,
			OriginalPath: `E:\Work\Repo`,
			ZipPrefix:    "04_proj/",
		},
		ManifestItem{
			ID:           "05_sub",
			Kind:         ItemKindDir,
			OriginalPath: `E:\Work\Repo\Sub`,
			ZipPrefix:    "05_sub/",
		},
		ManifestItem{
			ID:           "06_data",
			Kind:         ItemKindDir,
			OriginalPath: `F:\Data`,
			ZipPrefix:    "06_data/",
		},
	)

	// Bare username resolves beside current USERPROFILE parent.
	got, err := ResolveTargets(m, RemapOptions{
		UserProfile: "bob",
		DriveMap:    map[string]string{"f": "g:"},
		PrefixMaps: []PrefixMap{
			{From: `e:\work\repo`, To: `H:\Short`},
			{From: `E:\Work\Repo\Sub`, To: `H:\LongSub`},
		},
	})
	if err != nil {
		t.Fatalf("ResolveTargets error: %v", err)
	}
	want := []struct {
		id       string
		target   string
		remapped bool
	}{
		{"01_docs", filepath.Join(curProfile, "..", "bob", "Documents"), true},
		{"02_local", filepath.Join(curProfile, "..", "bob", "AppData", "Local", "MyApp"), true},
		{"03_roaming", filepath.Join(curProfile, "..", "bob", "AppData", "Roaming", "Tool"), true},
		{"04_proj", `H:\Short`, true},
		{"05_sub", `H:\LongSub`, true},
		{"06_data", `G:\Data`, true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d items, want %d", len(got), len(want))
	}
	for i, w := range want {
		wTarget := filepath.Clean(w.target)
		if got[i].ID != w.id || !strings.EqualFold(got[i].TargetPath, wTarget) || got[i].Remapped != w.remapped || got[i].Reason == "" {
			t.Errorf("item %d: got %+v, want id=%s target=%s remapped=%v", i, got[i], w.id, wTarget, w.remapped)
		}
	}

	// Bare RemapUser defaults to current %USERPROFILE%.
	gotCur, err := ResolveTargets(testManifest(m.Items[0]), RemapOptions{RemapUser: true})
	if err != nil {
		t.Fatalf("ResolveTargets RemapUser error: %v", err)
	}
	wantCur := filepath.Join(curProfile, "Documents")
	if !strings.EqualFold(gotCur[0].TargetPath, wantCur) || !gotCur[0].Remapped {
		t.Fatalf("RemapUser target = %+v, want %s", gotCur[0], wantCur)
	}

	// Full profile path overrides bare username resolution.
	fullTarget := `Z:\CustomProfile`
	gotFull, err := ResolveTargets(testManifest(m.Items[0]), RemapOptions{UserProfile: fullTarget})
	if err != nil {
		t.Fatalf("ResolveTargets full profile error: %v", err)
	}
	if !strings.EqualFold(gotFull[0].TargetPath, filepath.Join(fullTarget, "Documents")) {
		t.Fatalf("full profile target = %+v", gotFull[0])
	}

	// Unremapped item keeps OriginalPath with Remapped=false.
	gotOrig, err := ResolveTargets(testManifest(m.Items[5]), RemapOptions{})
	if err != nil {
		t.Fatalf("ResolveTargets unchanged error: %v", err)
	}
	if gotOrig[0].TargetPath != `F:\Data` || gotOrig[0].Remapped || gotOrig[0].Reason != "original" {
		t.Fatalf("unchanged item = %+v", gotOrig[0])
	}

	// SourceUserProfile fallback when PortablePath is empty.
	noPortable := testManifest(ManifestItem{
		ID:           "01_cfg",
		Kind:         ItemKindFile,
		OriginalPath: `c:\users\ALICE\app.ini`,
		ZipPrefix:    "01_cfg/",
	})
	gotFallback, err := ResolveTargets(noPortable, RemapOptions{UserProfile: "charlie"})
	if err != nil {
		t.Fatalf("ResolveTargets fallback error: %v", err)
	}
	wantFallback := filepath.Join(`D:\Profiles`, "charlie", "app.ini")
	if !strings.EqualFold(gotFallback[0].TargetPath, wantFallback) {
		t.Fatalf("fallback target = %+v, want %s", gotFallback[0], wantFallback)
	}
}

func TestResolveTargets_PrefixBeatsUserBeatsDrive(t *testing.T) {
	t.Setenv("USERPROFILE", `C:\Users\bob`)
	m := testManifest(ManifestItem{
		ID:           "01_docs",
		Kind:         ItemKindDir,
		OriginalPath: `C:\Users\alice\Documents`,
		PortablePath: `{USERPROFILE}\Documents`,
		ZipPrefix:    "01_docs/",
	})

	// UserProfile wins over DriveMap so bob's profile is not pushed onto another drive.
	got, err := ResolveTargets(m, RemapOptions{
		RemapUser: true,
		DriveMap:  map[string]string{"C": "D"},
	})
	if err != nil {
		t.Fatalf("ResolveTargets error: %v", err)
	}
	if got[0].TargetPath != `C:\Users\bob\Documents` {
		t.Fatalf("expected user profile rule to win over drive map, got %+v", got[0])
	}

	// PrefixMap wins over UserProfile and DriveMap.
	got2, err := ResolveTargets(m, RemapOptions{
		RemapUser:  true,
		DriveMap:   map[string]string{"C": "D"},
		PrefixMaps: []PrefixMap{{From: `C:\Users\alice\Documents`, To: `E:\Docs`}},
	})
	if err != nil {
		t.Fatalf("ResolveTargets error: %v", err)
	}
	if got2[0].TargetPath != `E:\Docs` {
		t.Fatalf("expected prefix rule to win, got %+v", got2[0])
	}
}

func TestResolveTargets_RefusesUnsafeTargetsAndCollisions(t *testing.T) {
	t.Setenv("USERPROFILE", `C:\Users\bob`)

	// Relative original path.
	if _, err := ResolveTargets(testManifest(ManifestItem{
		ID: "01_a", Kind: ItemKindDir, OriginalPath: `rel\dir`, ZipPrefix: "01_a/",
	}), RemapOptions{}); err == nil {
		t.Error("expected relative original path to be refused")
	}

	// Relative prefix remap target.
	base := testManifest(ManifestItem{
		ID: "01_a", Kind: ItemKindDir, OriginalPath: `C:\src\a`, ZipPrefix: "01_a/",
	})
	if _, err := ResolveTargets(base, RemapOptions{
		PrefixMaps: []PrefixMap{{From: `C:\src\a`, To: `relative\dest`}},
	}); err == nil {
		t.Error("expected relative remap target to be refused")
	}

	// Drive-root overwrite via prefix map.
	if _, err := ResolveTargets(base, RemapOptions{
		PrefixMaps: []PrefixMap{{From: `C:\src\a`, To: `D:\`}},
	}); err == nil {
		t.Error("expected drive-root target to be refused")
	}

	// Drive-root overwrite via drive map when original is drive root.
	rootManifest := testManifest(ManifestItem{
		ID: "01_root", Kind: ItemKindDir, OriginalPath: `D:\`, ZipPrefix: "01_root/",
	})
	if _, err := ResolveTargets(rootManifest, RemapOptions{
		DriveMap: map[string]string{"D": "E"},
	}); err == nil {
		t.Error("expected remapped drive-root overwrite to be refused")
	}

	// UNC share root overwrite.
	if _, err := ResolveTargets(base, RemapOptions{
		PrefixMaps: []PrefixMap{{From: `C:\src\a`, To: `\\server\share`}},
	}); err == nil {
		t.Error("expected UNC share root target to be refused")
	}

	// Path traversal in original path, portable path, user profile, and prefix map.
	if _, err := ResolveTargets(testManifest(ManifestItem{
		ID: "01_a", Kind: ItemKindDir, OriginalPath: `C:\src\..\evil`, ZipPrefix: "01_a/",
	}), RemapOptions{}); err == nil {
		t.Error("expected traversal in original path to be refused")
	}
	if _, err := ResolveTargets(testManifest(ManifestItem{
		ID: "01_a", Kind: ItemKindDir, OriginalPath: `C:\Users\alice\a`, PortablePath: `{USERPROFILE}\..\..\evil`, ZipPrefix: "01_a/",
	}), RemapOptions{RemapUser: true}); err == nil {
		t.Error("expected traversal in portable path to be refused")
	}
	if _, err := ResolveTargets(base, RemapOptions{
		PrefixMaps: []PrefixMap{{From: `C:\src\a`, To: `D:\safe\..\evil`}},
	}); err == nil {
		t.Error("expected traversal in prefix target to be refused")
	}
	if _, err := ResolveTargets(base, RemapOptions{UserProfile: `..`}); err == nil {
		t.Error("expected traversal username to be refused")
	}

	// Empty prefix remap target.
	if _, err := ResolveTargets(base, RemapOptions{
		PrefixMaps: []PrefixMap{{From: `C:\src\a`, To: "  "}},
	}); err == nil {
		t.Error("expected empty prefix target to be refused")
	}

	// Two items collapsing onto the same target file.
	twoFiles := testManifest(
		ManifestItem{ID: "01_a", Kind: ItemKindFile, OriginalPath: `C:\one\data.txt`, ZipPrefix: "01_a/"},
		ManifestItem{ID: "02_b", Kind: ItemKindFile, OriginalPath: `C:\two\data.txt`, ZipPrefix: "02_b/"},
	)
	if _, err := ResolveTargets(twoFiles, RemapOptions{
		PrefixMaps: []PrefixMap{
			{From: `C:\one\data.txt`, To: `D:\same\DATA.TXT`},
			{From: `C:\two\data.txt`, To: `D:\same\data.txt`},
		},
	}); err == nil {
		t.Error("expected colliding file targets to be refused")
	}

	// File collapsing inside a directory item target.
	overlap := testManifest(
		ManifestItem{ID: "01_dir", Kind: ItemKindDir, OriginalPath: `C:\dir`, ZipPrefix: "01_dir/"},
		ManifestItem{ID: "02_file", Kind: ItemKindFile, OriginalPath: `D:\other\f.txt`, ZipPrefix: "02_file/"},
	)
	if _, err := ResolveTargets(overlap, RemapOptions{
		PrefixMaps: []PrefixMap{
			{From: `D:\other\f.txt`, To: `C:\dir\f.txt`},
		},
	}); err == nil {
		t.Error("expected overlapping dir/file targets to be refused")
	}

	// Conflicting drive map keys normalizing to the same letter.
	if _, err := ResolveTargets(base, RemapOptions{
		DriveMap: map[string]string{"c": "D", "C:": "E"},
	}); err == nil {
		t.Error("expected conflicting drive map entries to be refused")
	}
}
