package main

import (
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"
)

// FILEDO-0528: exclusions, and a busy or changing file in `backup`
// (CLI-EVENT-STREAM 0.21 items O to Q).

// lockFile opens path sharing nothing, as a program that locks its file does.
func lockFile(t *testing.T, path string) func() {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			syscall.CloseHandle(h)
		}
	}
	t.Cleanup(release)
	return release
}

func shortRetry(t *testing.T) {
	saved := backupRetryDelay
	backupRetryDelay = time.Millisecond
	t.Cleanup(func() { backupRetryDelay = saved })
}

// runWords is one `backup <src> <words..>` and the numbers its result carries.
func (e *genEnv) runWords(t *testing.T, words ...string) (map[string]interface{}, error) {
	t.Helper()
	args := append([]string{e.src}, words...)
	o, err := parseBackupArgs("backup", args)
	if err != nil {
		t.Fatalf("parse %q: %v", args, err)
	}
	currentRun = &runOutcome{numbers: make(map[string]interface{})}
	err = runBackup(o, &HistoryLogger{})
	return currentRun.numbers, err
}

func TestBackupExcludeArgsAndRedaction(t *testing.T) {
	o, err := parseBackupArgs("backup", []string{`D:\Proj`, "--exclude-dir", "build", "--exclude-file=*.tmp", "-exclude-dir", "temp/gradle-tmp"})
	if err != nil {
		t.Fatal(err)
	}
	if got := o.excludes.dirRuleSpecs(); !reflect.DeepEqual(got, []string{"build", "temp/gradle-tmp"}) {
		t.Errorf("dir rules %q", got)
	}
	if got := o.excludes.fileRuleSpecs(); !reflect.DeepEqual(got, []string{"*.tmp"}) {
		t.Errorf("file rules %q", got)
	}
	for _, bad := range [][]string{
		{`D:\Proj`, "--exclude-dir"},
		{`D:\Proj`, "--exclude-file", ""},
		{`D:\Proj`, "--exclude-file", "[x"},
	} {
		if _, err := parseBackupArgs("backup", bad); err == nil || failureExitCode(err) != 10 {
			t.Errorf("parse %q = %v, want class 10", bad, err)
		}
	}
	if _, err := parseBackupArgs("restore", []string{`C:\b.zip`, "--exclude-dir", "build"}); err == nil || failureExitCode(err) != 10 {
		t.Errorf("restore took an exclusion: %v", err)
	}
	in := []string{"backup", `D:\Proj`, "--exclude-dir", "build", "--exclude-file=*.tmp", "--exclude-file", "*.log", "hunter2"}
	want := []string{"backup", `D:\Proj`, "--exclude-dir", "build", "--exclude-file=*.tmp", "--exclude-file", "*.log", "***"}
	if got := redactCredentialArgs(in); !reflect.DeepEqual(got, want) {
		t.Errorf("redact %q = %q, want %q", in, got, want)
	}
}

// TestBackupExcludeLeavesOut: excluded folders and files are not in the zip,
// the run is complete (Done), and the counts are published.
func TestBackupExcludeLeavesOut(t *testing.T) {
	e := newGenEnv(t)
	e.write(t, filepath.Join("build", "out.bin"), "build output")
	e.write(t, filepath.Join("sub", "build", "x.txt"), "nested build")
	e.write(t, "scratch.tmp", "temporary")
	got, err := e.runWords(t, "to", e.dest, "gen", "3", "level", "1", "--exclude-dir", "build", "--exclude-file", "*.TMP")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	zipPath := filepath.Join(e.dest, "Photos_001.zip")
	for _, gone := range []string{"build/out.bin", "sub/build/x.txt", "scratch.tmp", "build/", "sub/build/"} {
		if zipHas(t, zipPath, gone) {
			t.Errorf("%s is in the zip", gone)
		}
	}
	for _, kept := range []string{"a.txt", "sub/b.txt"} {
		if !zipHas(t, zipPath, kept) {
			t.Errorf("%s is missing from the zip", kept)
		}
	}
	for k, want := range map[string]int64{"excludedEntries": 3, "excludedDirs": 2, "excludedFiles": 1} {
		if v, ok := got[k]; !ok || v != want {
			t.Errorf("numbers[%q] = %v (%T), want %d", k, v, v, want)
		}
	}
	if v := got["leftOutFiles"]; v != 0 {
		t.Errorf("leftOutFiles = %v, want 0", v)
	}
}

// TestBackupIncompleteGenNeverDisplaces: a locked file is left out, the archive
// of the rest is published as Photos_incomplete.zip outside the set, ends Not
// proven exit 2 with backup-incomplete, retires nothing and carries no set key;
// a second incomplete run replaces only the first incomplete archive, and the
// next complete run retires as usual and clears it.
func TestBackupIncompleteGenNeverDisplaces(t *testing.T) {
	shortRetry(t)
	e := newGenEnv(t)
	if _, err := e.run(t, 1); err != nil {
		t.Fatalf("complete run: %v", err)
	}
	complete, err := os.ReadFile(filepath.Join(e.dest, "Photos_001.zip"))
	if err != nil {
		t.Fatal(err)
	}
	release := lockFile(t, filepath.Join(e.src, "sub", "b.txt"))
	for i := 1; i <= 2; i++ {
		got, err := e.run(t, 1)
		if err == nil || reasonOf(err) != reasonBackupIncomplete || failureExitCode(err) != 2 {
			t.Fatalf("incomplete run %d: err %v (reason %q), want backup-incomplete exit 2", i, err, reasonOf(err))
		}
		if v := got["leftOutFiles"]; v != 1 {
			t.Errorf("run %d: leftOutFiles = %v, want 1", i, v)
		}
		for _, k := range []string{"generation", "retiredGeneration", "keepCount"} {
			if _, ok := got[k]; ok {
				t.Errorf("run %d: an incomplete run carries %s", i, k)
			}
		}
		if names := e.names(t); !reflect.DeepEqual(names, []string{"Photos_001.zip", "Photos_incomplete.zip"}) {
			t.Fatalf("run %d: destination holds %q", i, names)
		}
		if b, _ := os.ReadFile(filepath.Join(e.dest, "Photos_001.zip")); !reflect.DeepEqual(b, complete) {
			t.Fatalf("run %d: the complete generation changed", i)
		}
		inc := filepath.Join(e.dest, "Photos_incomplete.zip")
		if !zipHas(t, inc, "a.txt") || zipHas(t, inc, "sub/b.txt") {
			t.Fatalf("run %d: the incomplete archive holds the wrong files", i)
		}
	}
	release()
	e.write(t, "d.txt", "delta")
	got, err := e.run(t, 1)
	if err != nil {
		t.Fatalf("complete run after the lock: %v", err)
	}
	wantNumbers(t, got, 1, 1, 1)
	if names := e.names(t); !reflect.DeepEqual(names, []string{"Photos_001.zip"}) {
		t.Fatalf("after the complete run the destination holds %q", names)
	}
	if !zipHas(t, filepath.Join(e.dest, "Photos_001.zip"), "d.txt") || !zipHas(t, filepath.Join(e.dest, "Photos_001.zip"), "sub/b.txt") {
		t.Fatal("the complete generation is not the new one")
	}
}

// TestBackupIncompleteSealedGen: a sealed incomplete run goes to
// Photos_incomplete.fd-sec beside the sealed set and leaves its one member
// alone; the next complete sealed run clears it.
func TestBackupIncompleteSealedGen(t *testing.T) {
	shortRetry(t)
	e := newGenEnv(t)
	if _, err := e.run(t, 1, "sec", "p:pw"); err != nil {
		t.Fatalf("complete sealed run: %v", err)
	}
	member, err := os.ReadFile(filepath.Join(e.dest, "Photos_001.fd-sec"))
	if err != nil {
		t.Fatal(err)
	}
	release := lockFile(t, filepath.Join(e.src, "a.txt"))
	got, err := e.run(t, 1, "sec", "p:pw")
	if reasonOf(err) != reasonBackupIncomplete || failureExitCode(err) != 2 {
		t.Fatalf("incomplete sealed run: err %v, want backup-incomplete exit 2", err)
	}
	if _, ok := got["generation"]; ok {
		t.Error("an incomplete sealed run carries generation")
	}
	if names := e.names(t); !reflect.DeepEqual(names, []string{"Photos_001.fd-sec", "Photos_incomplete.fd-sec"}) {
		t.Fatalf("destination holds %q", names)
	}
	if b, _ := os.ReadFile(filepath.Join(e.dest, "Photos_001.fd-sec")); !reflect.DeepEqual(b, member) {
		t.Fatal("the sealed member changed")
	}
	release()
	if _, err := e.run(t, 1, "sec", "p:pw"); err != nil {
		t.Fatalf("complete sealed run after the lock: %v", err)
	}
	if names := e.names(t); !reflect.DeepEqual(names, []string{"Photos_001.fd-sec"}) {
		t.Fatalf("after the complete run the destination holds %q", names)
	}
}

// TestBackupIncompleteKeepDaysAndPlain: a dated set's incomplete archive is
// Photos-incomplete.zip with no retention key; a plain run keeps its name and
// still ends backup-incomplete.
func TestBackupIncompleteKeepDaysAndPlain(t *testing.T) {
	shortRetry(t)
	e := newGenEnv(t)
	lockFile(t, filepath.Join(e.src, "a.txt"))
	got, err := e.runWords(t, "to", e.dest, "keep-days", "7", "level", "1")
	if reasonOf(err) != reasonBackupIncomplete {
		t.Fatalf("keep-days: err %v, want backup-incomplete", err)
	}
	for _, k := range []string{"retiredCount", "keptCount", "keepDays"} {
		if _, ok := got[k]; ok {
			t.Errorf("keep-days: an incomplete run carries %s", k)
		}
	}
	if names := e.names(t); !reflect.DeepEqual(names, []string{"Photos-incomplete.zip"}) {
		t.Fatalf("keep-days: destination holds %q", names)
	}
	plain := filepath.Join(e.dest, "plain.zip")
	if _, err := e.runWords(t, "to", plain, "level", "1"); reasonOf(err) != reasonBackupIncomplete || failureExitCode(err) != 2 {
		t.Fatalf("plain: err %v, want backup-incomplete exit 2", err)
	}
	if !zipHas(t, plain, "sub/b.txt") || zipHas(t, plain, "a.txt") {
		t.Fatal("plain: the archive holds the wrong files")
	}
}
