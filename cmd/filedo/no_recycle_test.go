//go:build windows

package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func writeZipWithEntry(t *testing.T, zipPath, entryName, content string) {
	t.Helper()
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	w, err := zw.Create(entryName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func clearAgentEnvForTest(t *testing.T) {
	t.Helper()
	for _, v := range agentEnvVars {
		t.Setenv(v, "")
	}
	t.Setenv(envNoRecycleName, "")
	t.Setenv("FILEDO_ORIGIN", "")
	savedMcp := mcpCallChild
	savedID := runIdentity
	mcpCallChild = false
	runIdentity = runIdentityState{}
	t.Cleanup(func() {
		mcpCallChild = savedMcp
		runIdentity = savedID
	})
}

func TestNoRecycleEnvOptOut(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	fb.setVolume(filepath.VolumeName(work)+`\`, recycleVolumeInfo{Supported: false, Reason: "no Recycle Bin here"})

	write := func(rel, body string) string {
		p := filepath.Join(work, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("enabled skips recycle bin across verbs", func(t *testing.T) {
		clearAgentEnvForTest(t)
		t.Setenv(envNoRecycleName, "1")
		before := fb.singleCalls + fb.batchCalls

		// delete
		delTarget := write(`del\a.txt`, "gone")
		ans, raw, code := runJSONDispatch(t, "delete", delTarget, "--yes", "--json")
		if code != 0 || ans.Data["storage"] != "none" {
			t.Fatalf("delete: code=%d storage=%v raw=%s", code, ans.Data["storage"], raw)
		}
		if _, err := os.Stat(delTarget); !os.IsNotExist(err) {
			t.Fatalf("delete left file behind: %v", err)
		}

		// move --replace
		mvSrc := write(`mv\src.txt`, "new-mv")
		mvDst := write(`mv\dst.txt`, "old-mv")
		ans, raw, code = runJSONDispatch(t, "move", mvSrc, mvDst, "--replace", "--yes", "--json")
		if code != 0 || ans.Undo.Storage != "none" {
			t.Fatalf("move --replace: code=%d undo=%+v raw=%s", code, ans.Undo, raw)
		}
		if got, _ := os.ReadFile(mvDst); string(got) != "new-mv" {
			t.Fatalf("move dst got %q, want %q", got, "new-mv")
		}

		// copy replace
		cpSrc := write(`cp\src.txt`, "new-cp")
		cpDst := write(`cp\dst.txt`, "old-cp")
		ans, raw, code = runJSONDispatch(t, "copy", cpSrc, cpDst, "replace", "--json")
		if code != 0 || ans.Undo.Storage != "none" {
			t.Fatalf("copy replace: code=%d undo=%+v raw=%s", code, ans.Undo, raw)
		}
		if got, _ := os.ReadFile(cpDst); string(got) != "new-cp" {
			t.Fatalf("copy dst got %q, want %q", got, "new-cp")
		}

		// replace-text
		rtFile := write(`rt\note.txt`, "hello world")
		oldF := write(`rt\old.txt`, "hello")
		newF := write(`rt\new.txt`, "bye")
		ans, raw, code = runJSONDispatch(t, "replace-text", rtFile, "--old-file", oldF, "--new-file", newF, "--json")
		if code != 0 || ans.Undo.Storage != "none" {
			t.Fatalf("replace-text: code=%d undo=%+v raw=%s", code, ans.Undo, raw)
		}
		if got, _ := os.ReadFile(rtFile); string(got) != "bye world" {
			t.Fatalf("replace-text got %q, want %q", got, "bye world")
		}

		// archive extract --replace (single entry)
		zipPath := filepath.Join(work, "arc.zip")
		writeZipWithEntry(t, zipPath, "x.txt", "from-zip")
		arcOut := write(`arc\x.txt`, "old-zip")
		ans, raw, code = runJSONDispatch(t, "archive", "extract", zipPath, "--entry", "x.txt", "--out", arcOut, "--replace", "--json")
		if code != 0 || ans.Undo.Storage != "none" {
			t.Fatalf("archive extract --replace (single): code=%d undo=%+v raw=%s", code, ans.Undo, raw)
		}
		if got, _ := os.ReadFile(arcOut); string(got) != "from-zip" {
			t.Fatalf("archive single dst got %q, want %q", got, "from-zip")
		}

		// archive extract --replace (to dir)
		arcDir := filepath.Join(work, "arc-dir")
		arcDirFile := write(`arc-dir\x.txt`, "old-dir-zip")
		ans, raw, code = runJSONDispatch(t, "archive", "extract", zipPath, "to", arcDir, "--replace", "--json")
		if code != 0 || ans.Undo.Storage != "none" {
			t.Fatalf("archive extract --replace (dir): code=%d undo=%+v raw=%s", code, ans.Undo, raw)
		}
		if got, _ := os.ReadFile(arcDirFile); string(got) != "from-zip" {
			t.Fatalf("archive dir dst got %q, want %q", got, "from-zip")
		}

		if got := (fb.singleCalls + fb.batchCalls) - before; got != 0 {
			t.Fatalf("FILEDO_NO_RECYCLE=1 still used Recycle Bin %d time(s)", got)
		}
	})

	t.Run("clean environment keeps default recycle bin behavior", func(t *testing.T) {
		clearAgentEnvForTest(t)
		fb.setVolume(filepath.VolumeName(work)+`\`, recycleVolumeInfo{Supported: true, VolumeRoot: filepath.VolumeName(work) + `\`, MaxCapacityBytes: 1 << 30, RecycleBinDir: filepath.Join(work, "bin")})
		before := fb.singleCalls + fb.batchCalls

		target := write(`clean\keep.txt`, "recycled")
		ans, raw, code := runJSONDispatch(t, "delete", target, "--yes", "--json")
		if code != 0 {
			t.Fatalf("delete in clean env: code=%d raw=%s", code, raw)
		}
		if got := (fb.singleCalls + fb.batchCalls) - before; got == 0 {
			t.Fatalf("expected Recycle Bin call in clean env, got 0 (storage=%v)", ans.Data["storage"])
		}
	})

	t.Run("disabled keeps default recycle bin behavior", func(t *testing.T) {
		clearAgentEnvForTest(t)
		t.Setenv(envNoRecycleName, "0")
		fb.setVolume(filepath.VolumeName(work)+`\`, recycleVolumeInfo{Supported: true, VolumeRoot: filepath.VolumeName(work) + `\`, MaxCapacityBytes: 1 << 30, RecycleBinDir: filepath.Join(work, "bin")})
		before := fb.singleCalls + fb.batchCalls

		target := write(`def\keep.txt`, "recycled")
		ans, raw, code := runJSONDispatch(t, "delete", target, "--yes", "--json")
		if code != 0 {
			t.Fatalf("delete with FILEDO_NO_RECYCLE=0: code=%d raw=%s", code, raw)
		}
		if got := (fb.singleCalls + fb.batchCalls) - before; got == 0 {
			t.Fatalf("expected Recycle Bin call when FILEDO_NO_RECYCLE=0, got 0 (storage=%v)", ans.Data["storage"])
		}
	})

	t.Run("agent env auto-detects and skips recycle bin", func(t *testing.T) {
		fb.setVolume(filepath.VolumeName(work)+`\`, recycleVolumeInfo{Supported: false, Reason: "no Recycle Bin here"})
		cases := []struct {
			key string
			val string
		}{
			{"CLAUDECODE", "1"},
			{"ANTIGRAVITY_AGENT", "1"},
			{"CODEX_THREAD_ID", "t1"},
			{"SZA_AGENT_ID", "bot-1"},
			{"FMS_AGENT_ID", "bot-2"},
		}
		for _, tc := range cases {
			clearAgentEnvForTest(t)
			t.Setenv(tc.key, tc.val)
			before := fb.singleCalls + fb.batchCalls
			target := write(`agent\`+tc.key+`.txt`, "bye")
			ans, raw, code := runJSONDispatch(t, "delete", target, "--yes", "--json")
			if code != 0 || ans.Data["storage"] != "none" {
				t.Fatalf("%s=%s: code=%d storage=%v raw=%s", tc.key, tc.val, code, ans.Data["storage"], raw)
			}
			if got := (fb.singleCalls + fb.batchCalls) - before; got != 0 {
				t.Fatalf("%s=%s used Recycle Bin %d time(s)", tc.key, tc.val, got)
			}
		}
	})

	t.Run("explicit zero and owner origin override agent env", func(t *testing.T) {
		fb.setVolume(filepath.VolumeName(work)+`\`, recycleVolumeInfo{Supported: true, VolumeRoot: filepath.VolumeName(work) + `\`, MaxCapacityBytes: 1 << 30, RecycleBinDir: filepath.Join(work, "bin")})

		clearAgentEnvForTest(t)
		t.Setenv("CLAUDECODE", "1")
		t.Setenv(envNoRecycleName, "0")
		before := fb.singleCalls + fb.batchCalls
		t1 := write(`override\zero.txt`, "keep")
		if ans, raw, code := runJSONDispatch(t, "delete", t1, "--yes", "--json"); code != 0 || (fb.singleCalls+fb.batchCalls)-before == 0 {
			t.Fatalf("FILEDO_NO_RECYCLE=0 inside agent env failed: code=%d storage=%v raw=%s", code, ans.Data["storage"], raw)
		}

		clearAgentEnvForTest(t)
		t.Setenv("CLAUDECODE", "1")
		runIdentity = runIdentityState{origin: "owner", originGiven: true}
		before = fb.singleCalls + fb.batchCalls
		t2 := write(`override\owner.txt`, "keep")
		if ans, raw, code := runJSONDispatch(t, "delete", t2, "--yes", "--json"); code != 0 || (fb.singleCalls+fb.batchCalls)-before == 0 {
			t.Fatalf("--origin owner inside agent env failed: code=%d storage=%v raw=%s", code, ans.Data["storage"], raw)
		}
	})

	t.Run("mcp spare child skips recycle bin in clean env", func(t *testing.T) {
		clearAgentEnvForTest(t)
		mcpCallChild = true
		fb.setVolume(filepath.VolumeName(work)+`\`, recycleVolumeInfo{Supported: false, Reason: "no Recycle Bin here"})
		before := fb.singleCalls + fb.batchCalls

		target := write(`spare\a.txt`, "gone")
		ans, raw, code := runJSONDispatch(t, "delete", target, "--yes", "--json")
		if code != 0 || ans.Data["storage"] != "none" {
			t.Fatalf("mcpCallChild delete: code=%d storage=%v raw=%s", code, ans.Data["storage"], raw)
		}
		if got := (fb.singleCalls + fb.batchCalls) - before; got != 0 {
			t.Fatalf("mcpCallChild used Recycle Bin %d time(s)", got)
		}
	})

	t.Run("atomic mode overrides env opt-out and agent env", func(t *testing.T) {
		clearAgentEnvForTest(t)
		t.Setenv(envNoRecycleName, "1")
		t.Setenv("CLAUDECODE", "1")
		fb.setVolume(filepath.VolumeName(work)+`\`, recycleVolumeInfo{Supported: true, VolumeRoot: filepath.VolumeName(work) + `\`, MaxCapacityBytes: 1 << 30, RecycleBinDir: filepath.Join(work, "bin")})
		before := fb.singleCalls + fb.batchCalls

		target := write(`atomic\a.txt`, "safe")
		ans, raw, code := runJSONDispatch(t, "--atomic", "delete", target, "--yes", "--json")
		if code != 0 {
			t.Fatalf("--atomic delete with FILEDO_NO_RECYCLE=1 failed: code=%d raw=%s", code, raw)
		}
		if got := (fb.singleCalls + fb.batchCalls) - before; got == 0 {
			t.Fatalf("expected --atomic delete to keep Recycle Bin undo, got 0 calls (storage=%v)", ans.Data["storage"])
		}
	})

	t.Run("apply delete plan skips recycle bin under env opt-out", func(t *testing.T) {
		clearAgentEnvForTest(t)
		t.Setenv(envNoRecycleName, "1")
		before := fb.singleCalls + fb.batchCalls

		target := write(`apply\a.txt`, "gone")
		planPath := filepath.Join(work, `apply\plan.json`)
		if _, raw, code := runJSONDispatch(t, "delete", target, "--dry-run", "--plan-out", planPath, "--json"); code != 0 {
			t.Fatalf("delete --dry-run --plan-out: code=%d raw=%s", code, raw)
		}
		if _, raw, code := runJSONDispatch(t, "apply", planPath, "--yes", "--json"); code != 0 {
			t.Fatalf("apply delete plan: code=%d raw=%s", code, raw)
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("apply delete plan left file behind: %v", err)
		}
		if got := (fb.singleCalls + fb.batchCalls) - before; got != 0 {
			t.Fatalf("apply delete plan used Recycle Bin %d time(s)", got)
		}
	})

	t.Run("restore into-existing is not refused under env opt-out", func(t *testing.T) {
		clearAgentEnvForTest(t)
		t.Setenv(envNoRecycleName, "1")

		zipPath := filepath.Join(work, "into.zip")
		writeZipWithEntry(t, zipPath, "in.txt", "restored")
		kept := write(`into\mine.txt`, "kept")
		dest := filepath.Dir(kept)
		if _, raw, code := runJSONDispatch(t, "restore", zipPath, "to", dest, "into-existing", "--json"); code != 0 {
			t.Fatalf("restore into-existing: code=%d raw=%s", code, raw)
		}
		if got, _ := os.ReadFile(filepath.Join(dest, "in.txt")); string(got) != "restored" {
			t.Fatalf("restored file got %q", got)
		}
		if got, _ := os.ReadFile(kept); string(got) != "kept" {
			t.Fatalf("existing file got %q", got)
		}
		if _, raw, code := runJSONDispatch(t, "restore", zipPath, "to", dest, "into-existing", "--permanent", "--json"); code != 10 {
			t.Fatalf("explicit --permanent: code=%d raw=%s", code, raw)
		}
	})

	t.Run("parseCopyFlags sets copyAllowPermanent under env opt-out", func(t *testing.T) {
		clearAgentEnvForTest(t)
		t.Setenv(envNoRecycleName, "1")
		if err := parseCopyFlags("copy", []string{"--replace"}); err != nil {
			t.Fatalf("parseCopyFlags (opt-out=1): %v", err)
		}
		if !copyAllowPermanent {
			t.Fatalf("expected copyAllowPermanent=true under FILEDO_NO_RECYCLE=1")
		}
		t.Setenv(envNoRecycleName, "0")
		if err := parseCopyFlags("copy", []string{"--replace"}); err != nil {
			t.Fatalf("parseCopyFlags (opt-out=0): %v", err)
		}
		if copyAllowPermanent {
			t.Fatalf("expected copyAllowPermanent=false under FILEDO_NO_RECYCLE=0")
		}
	})

	t.Run("fdsec arg parsers honor env opt-out without breaking read-only or temp modes", func(t *testing.T) {
		clearAgentEnvForTest(t)
		t.Setenv(envNoRecycleName, "1")

		o, err := parseFdsecArgs([]string{"del", "p:secret"}, "secure")
		if err != nil || !o.permanent {
			t.Fatalf("parseFdsecArgs secure: err=%v perm=%v", err, o != nil && o.permanent)
		}
		o, err = parseFdsecArgs([]string{"del", "p:secret"}, "unsecure")
		if err != nil || !o.permanent {
			t.Fatalf("parseFdsecArgs unsecure: err=%v perm=%v", err, o != nil && o.permanent)
		}
		o, err = parseFdsecArgs([]string{"p:secret"}, "verify")
		if err != nil || o.permanent {
			t.Fatalf("parseFdsecArgs verify: err=%v perm=%v", err, o != nil && o.permanent)
		}
		o, err = parseFdsecArgs([]string{"p:secret"}, "reveal")
		if err != nil || o.permanent {
			t.Fatalf("parseFdsecArgs reveal: err=%v perm=%v", err, o != nil && o.permanent)
		}
		eo, err := parseFdsecEntryArgs("extract", []string{"to", filepath.Join(work, "out")})
		if err != nil || !eo.permanent {
			t.Fatalf("parseFdsecEntryArgs extract to: err=%v perm=%v", err, eo != nil && eo.permanent)
		}
		eo, err = parseFdsecEntryArgs("extract", []string{"--temp"})
		if err != nil || eo.permanent {
			t.Fatalf("parseFdsecEntryArgs extract --temp: err=%v perm=%v", err, eo != nil && eo.permanent)
		}
	})

	t.Run("cd from list skips recycle bin under env opt-out", func(t *testing.T) {
		clearAgentEnvForTest(t)
		t.Setenv(envNoRecycleName, "1")
		before := fb.singleCalls + fb.batchCalls

		a := write(`dup\a.txt`, "same-duplicate-payload")
		b := write(`dup\b.txt`, "same-duplicate-payload")
		listPath := write(`dup\roots.lst`, "# Group 1 (2 files, 22 B each)\n* "+a+"\n  "+b+"\n")
		if _, raw, code := runJSONDispatch(t, "cd", "from", "list", listPath, "del", "-y", "--json"); code != 0 {
			t.Fatalf("cd from list del: code=%d raw=%s", code, raw)
		}
		if got := (fb.singleCalls + fb.batchCalls) - before; got != 0 {
			t.Fatalf("cd from list del used Recycle Bin %d time(s)", got)
		}
		left := 0
		for _, p := range []string{a, b} {
			if _, err := os.Stat(p); err == nil {
				left++
			}
		}
		if left != 1 {
			t.Fatalf("expected 1 duplicate survivor, got %d", left)
		}
	})
}
