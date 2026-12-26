package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"filedo/statedir"
)

func TestSharedInstallFolderCopyAndMkdir(t *testing.T) {
	work := t.TempDir()
	state := t.TempDir()
	install := filepath.Join(work, "install")
	source := filepath.Join(work, "source")
	for _, dir := range []string{install, source} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(install, "filedo.exe")
	program, err := os.ReadFile(filedoExe)
	if err != nil {
		t.Fatal(err)
	}
	write(exe, program)
	runAt := func(binary string, wantCode int, wantReason string, args ...string) machineAnswer {
		t.Helper()
		cmd := exec.Command(binary, append(args, "--json")...)
		cmd.Dir = work
		cmd.Env = append(os.Environ(),
			statedir.EnvOverride+"="+state,
			"FILEDO_FDSEC_REVEAL_ROOT="+revealRoot(work),
		)
		out, err := cmd.CombinedOutput()
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatal(err)
			}
			code = exitErr.ExitCode()
		}
		var answer machineAnswer
		if err := json.Unmarshal(out, &answer); err != nil {
			t.Fatalf("%v: invalid JSON: %v: %s", args, err, out)
		}
		if code != wantCode || answer.ExitCode != code || answer.Reason != wantReason {
			t.Fatalf("%v: want exit %d %q, got process exit %d: %s", args, wantCode, wantReason, code, out)
		}
		return answer
	}
	assertContents := func(path, want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%q: got %d bytes, want %q, error %v", path, len(got), want, err)
		}
	}

	sibling := filepath.Join(source, "sibling.exe")
	installedSibling := filepath.Join(install, "sibling.exe")
	write(sibling, []byte("first"))
	runAt(exe, 0, "", "copy", sibling, install, "replace", "--permanent")
	assertContents(installedSibling, "first")
	write(sibling, []byte("second"))
	runAt(exe, 0, "", "copy", sibling, install, "replace", "--permanent")
	assertContents(installedSibling, "second")
	answer := runAt(exe, 0, "", "mkdir", install, "--no-undo")
	if answer.Numbers["existingFolders"] != float64(1) {
		t.Fatalf("mkdir did not report the existing folder: %+v", answer.Numbers)
	}
	runAt(exe, 0, "", "mkdir", filepath.Join(install, "tools"), "--no-undo")
	list := filepath.Join(work, "copy.lst")
	batchSource := filepath.Join(source, "batch.txt")
	write(batchSource, []byte("batch"))
	write(list, []byte(fmt.Sprintf("mkdir %q --no-undo\r\ncopy %q %q replace --permanent\r\n",
		filepath.ToSlash(install), filepath.ToSlash(batchSource), filepath.ToSlash(install))))
	runAt(exe, 0, "", "from", list)
	assertContents(filepath.Join(install, "batch.txt"), "batch")

	for _, name := range []string{"filedo_win.exe", "history.json"} {
		write(filepath.Join(install, name), nil)
		write(filepath.Join(source, name), []byte("incoming"))
		runAt(exe, 12, reasonProtectedTarget, "copy", filepath.Join(source, name), install, "replace", "--permanent")
		runAt(exe, 12, reasonProtectedTarget, "copy", filepath.Join(source, name), install)
		assertContents(filepath.Join(install, name), "")
	}
	runAt(exe, 12, reasonProtectedTarget, "copy", sibling, filepath.Join(install, "FILEDO.EXE"), "replace", "--permanent")
	runAt(exe, 12, reasonProtectedTarget, "copy", source, install, "replace", "--permanent")
	runAt(exe, 12, reasonProtectedTarget, "copy", source, install, "replace", "--dry-run")

	plan := filepath.Join(work, "copy-plan.json")
	sidecar := filepath.Join(source, "filedo_win.exe")
	outside := filepath.Join(work, "outside", "filedo_win.exe")
	runAt(exe, 0, "", "copy", sidecar, outside, "replace", "--permanent")
	assertContents(outside, "incoming")
	runAt(filedoExe, 0, "", "copy", sidecar, install, "replace", "--permanent", "--dry-run", "--plan-out", plan)
	runAt(exe, 12, reasonProtectedTarget, "apply", plan, "--yes", "--permanent")
	assertContents(filepath.Join(install, "filedo_win.exe"), "")

	plan = filepath.Join(work, "sibling-plan.json")
	write(sibling, []byte("third version"))
	runAt(exe, 0, "", "copy", sibling, install, "replace", "--permanent", "--dry-run", "--plan-out", plan)
	runAt(exe, 0, "", "apply", plan, "--yes", "--permanent")
	assertContents(installedSibling, "third version")

	runAt(exe, 12, reasonProtectedTarget, "copy", sibling, work, "replace", "--permanent")
	runAt(exe, 12, reasonProtectedTarget, "delete", install, "--yes")
	runAt(exe, 12, reasonNeedsPerson, install, "wipe", "--force")
	runAt(exe, 12, reasonProtectedTarget, install, "wipe", "--dry-run")
	runAt(exe, 12, reasonProtectedTarget, "mirror", source, install, "--dry-run")
}
