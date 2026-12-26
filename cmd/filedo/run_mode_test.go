//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

type fakeVerifyReader struct {
	data       []byte
	unbuffered bool
}

func (r *fakeVerifyReader) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(r.data)) {
		return 0, os.ErrInvalid
	}
	n := copy(p, r.data[off:])
	if off+int64(n) == int64(len(r.data)) {
		return n, nil
	}
	return n, nil
}

func (r *fakeVerifyReader) Size() int64      { return int64(len(r.data)) }
func (r *fakeVerifyReader) Unbuffered() bool { return r.unbuffered }
func (r *fakeVerifyReader) Close() error     { return nil }

func resetRunStateForModeTest(t *testing.T) {
	t.Helper()
	prevPending := pendingRunModes
	prevActive := setActiveRunModes(RunModes{})
	t.Cleanup(func() {
		pendingRunModes = prevPending
		setActiveRunModes(prevActive)
		currentRun.mu.Lock()
		currentRun.begun = false
		currentRun.defects = 0
		currentRun.defectReason = ""
		currentRun.failures = 0
		currentRun.failureCode = 0
		currentRun.failureReason = ""
		currentRun.failureMessage = ""
		currentRun.notProven = false
		currentRun.mu.Unlock()
	})
}

func TestExtractRunModeFlags(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantArgs []string
		wantMode RunModes
		wantErr  bool
	}{
		{
			name:     "default no flags",
			args:     []string{"copy", "a", "b"},
			wantArgs: []string{"copy", "a", "b"},
			wantMode: RunModes{},
		},
		{
			name:     "turbo alias fastest",
			args:     []string{"copy", "a", "b", "--fastest", "--verified"},
			wantArgs: []string{"copy", "a", "b"},
			wantMode: RunModes{Turbo: true, Verified: true},
		},
		{
			name:     "background alias bg and verify-write",
			args:     []string{"--bg", "move", "a", "b", "--verify-write"},
			wantArgs: []string{"move", "a", "b"},
			wantMode: RunModes{Background: true, Verified: true},
		},
		{
			name:     "hash --verify stays untouched",
			args:     []string{"hash", "folder", "--verify", "sums.sha256", "--turbo"},
			wantArgs: []string{"hash", "folder", "--verify", "sums.sha256"},
			wantMode: RunModes{Turbo: true},
		},
		{
			name:     "stops at double dash",
			args:     []string{"--turbo", "--", "--background"},
			wantArgs: []string{"--", "--background"},
			wantMode: RunModes{Turbo: true},
		},
		{
			name:    "turbo and background conflict",
			args:    []string{"copy", "a", "b", "--turbo", "--background"},
			wantErr: true,
		},
		{
			name:    "equals value refused",
			args:    []string{"copy", "a", "b", "--verified=true"},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotArgs, gotMode, err := extractRunModeFlags(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (args=%v mode=%+v)", gotArgs, gotMode)
				}
				var jr *jsonRefusalError
				if !errors.As(err, &jr) || jr.code != 10 {
					t.Fatalf("expected exit 10 jsonRefusalError, got %T: %v", err, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotMode != tc.wantMode {
				t.Fatalf("mode = %+v, want %+v", gotMode, tc.wantMode)
			}
			if strings.Join(gotArgs, "\x00") != strings.Join(tc.wantArgs, "\x00") {
				t.Fatalf("args = %v, want %v", gotArgs, tc.wantArgs)
			}
		})
	}
}

func TestRunModeConflictAndRefusals(t *testing.T) {
	if err := (RunModes{Turbo: true, Background: true}).ValidateConflict(); err == nil {
		t.Fatalf("expected conflict error for Turbo+Background")
	} else if jsonRefusalReason(err) != reasonBadArgument {
		t.Fatalf("reason = %q, want %q", jsonRefusalReason(err), reasonBadArgument)
	}

	refuseCases := []struct {
		op   string
		mode RunModes
	}{
		{"help", RunModes{Turbo: true}},
		{"hist", RunModes{Background: true}},
		{"list", RunModes{Verified: true}},
		{"hash", RunModes{Verified: true}},
		{"replace-text-dry-run", RunModes{Verified: true}},
		{"wait", RunModes{Turbo: true}},
		{"sys", RunModes{Background: true}},
		{"vd status", RunModes{Verified: true}},
		{"undo list", RunModes{Verified: true}},
		{"speed", RunModes{Turbo: true}},
		{"test", RunModes{Turbo: true}},
		{"test", RunModes{Verified: true}},
		{"compare", RunModes{Verified: true}},
		{"check", RunModes{Verified: true}},
	}
	for _, rc := range refuseCases {
		err := validateRunModes(rc.op, rc.mode)
		if err == nil {
			t.Errorf("%s (%+v): expected refusal error, got nil", rc.op, rc.mode)
			continue
		}
		var jr *jsonRefusalError
		if !errors.As(err, &jr) || jr.code != 10 || jr.reason != reasonBadArgument {
			t.Errorf("%s (%+v): expected exit 10 bad-argument refusal, got %v", rc.op, rc.mode, err)
		}
	}

	allowCases := []struct {
		op   string
		mode RunModes
	}{
		{"copy", RunModes{Turbo: true, Verified: true}},
		{"move", RunModes{Background: true, Verified: true}},
		{"hash-write", RunModes{Turbo: true, Verified: true}},
		{"hash", RunModes{Turbo: true}},
		{"backup", RunModes{Turbo: true, Verified: true}},
		{"restore", RunModes{Background: true, Verified: true}},
		{"replace-text", RunModes{Turbo: true, Verified: true}},
		{"rehash", RunModes{Background: true, Verified: true}},
		{"secure", RunModes{Turbo: true, Verified: true}},
		{"unsecure", RunModes{Background: true, Verified: true}},
		{"wipe", RunModes{Background: true, Verified: true}},
		{"fill", RunModes{Turbo: true, Verified: true}},
		{"vd new", RunModes{Turbo: true, Verified: true}},
		{"test", RunModes{Background: true}},
	}
	for _, ac := range allowCases {
		if err := validateRunModes(ac.op, ac.mode); err != nil {
			t.Errorf("%s (%+v): expected allowed, got %v", ac.op, ac.mode, err)
		}
	}
}

// pinPriorityClass gives the test a known starting class and puts the inherited
// one back afterwards: a hosted runner may start the process below normal
// (FILEDO-0516).
func pinPriorityClass(t *testing.T, class uint32) {
	t.Helper()
	inherited := queryProcessPriorityInfo().PriorityClass
	h := uintptr(windows.CurrentProcess())
	if r, _, err := procRMSetPriorityClass.Call(h, uintptr(class)); r == 0 {
		t.Fatalf("cannot set starting priority class 0x%x: %v", class, err)
	}
	t.Logf("priority class: inherited=0x%x pinned=0x%x", inherited, class)
	t.Cleanup(func() {
		if inherited != 0 {
			_, _, _ = procRMSetPriorityClass.Call(h, uintptr(inherited))
		}
	})
}

// Background mode reports NORMAL through GetPriorityClass, so the background
// test below cannot see a lost class restore. Turbo changes the class itself.
func TestApplyRunModeProcessTurbo(t *testing.T) {
	pinPriorityClass(t, winPriorityNormal)
	restore := applyRunModeProcess(RunModes{Turbo: true})
	during := queryProcessPriorityInfo()
	restore()
	after := queryProcessPriorityInfo()

	if during.PriorityClass != winPriorityAboveNormal {
		t.Fatalf("turbo priority class = 0x%x, want 0x%x", during.PriorityClass, winPriorityAboveNormal)
	}
	if after.PriorityClass != winPriorityNormal {
		t.Fatalf("priority class not restored: before=0x%x after=0x%x", winPriorityNormal, after.PriorityClass)
	}
}

func TestApplyRunModeProcessBackground(t *testing.T) {
	pinPriorityClass(t, winPriorityNormal)
	before := queryProcessPriorityInfo()
	restore := applyRunModeProcess(RunModes{Background: true})
	during := queryProcessPriorityInfo()
	restore()
	after := queryProcessPriorityInfo()

	if during.MemoryPriority != winMemoryPriorityVeryLow && during.PriorityClass != winPriorityIdle && during.PriorityClass == before.PriorityClass && before.PriorityClass != 0 {
		t.Logf("priority snapshot unchanged (before=%+v during=%+v); OS may restrict background begin under current token", before, during)
	}
	if before.PriorityClass != 0 && after.PriorityClass != before.PriorityClass {
		t.Fatalf("priority class not restored: before=0x%x after=0x%x", before.PriorityClass, after.PriorityClass)
	}
}

func TestWorkersForDriveKindRunModes(t *testing.T) {
	resetRunStateForModeTest(t)

	setActiveRunModes(RunModes{})
	defNVMe := workersForDriveKind(OpDriveNVMe, WorkloadCPURead, 8)
	defHDD := workersForDriveKind(OpDriveHDD, WorkloadCPURead, 8)

	setActiveRunModes(RunModes{Turbo: true})
	turboNVMe := workersForDriveKind(OpDriveNVMe, WorkloadCPURead, 8)
	turboHDD := workersForDriveKind(OpDriveHDD, WorkloadCPURead, 8)
	if turboNVMe <= defNVMe {
		t.Fatalf("turbo NVMe workers = %d, expected > default %d", turboNVMe, defNVMe)
	}
	if turboHDD != defHDD || turboHDD != 1 {
		t.Fatalf("turbo HDD I/O workers = %d, want 1 (same as default %d)", turboHDD, defHDD)
	}

	setActiveRunModes(RunModes{Background: true})
	bgNVMe := workersForDriveKind(OpDriveNVMe, WorkloadCPURead, 8)
	bgBackup := workersForDriveKind(OpDriveSSD, WorkloadBackupCPU, 8)
	if bgNVMe != 1 || bgBackup != 1 {
		t.Fatalf("background workers = (nvme=%d, backup=%d), want (1, 1)", bgNVMe, bgBackup)
	}
}

func TestVerifyWrittenFileAndMismatch(t *testing.T) {
	resetRunStateForModeTest(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.bin")
	payload := bytes.Repeat([]byte("FileDO-Verify-Test-"), 64)
	if err := os.WriteFile(p, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)

	if err := verifyWrittenFile(context.Background(), p, sum, int64(len(payload))); err != nil {
		t.Fatalf("happy-path verifyWrittenFile failed: %v", err)
	}

	corrupted := append([]byte(nil), payload...)
	corrupted[17] ^= 0xff
	saved := openForVerify
	t.Cleanup(func() { openForVerify = saved })
	openForVerify = func(string) (verifyReader, error) {
		return &fakeVerifyReader{data: corrupted, unbuffered: true}, nil
	}

	err := verifyWrittenFile(context.Background(), p, sum, int64(len(payload)))
	if err == nil {
		t.Fatalf("expected verify-mismatch error, got nil")
	}
	if !isVerifyMismatch(err) {
		t.Fatalf("expected isVerifyMismatch(err) == true, got false (%v)", err)
	}
	if !errors.Is(err, errDefect) {
		t.Fatalf("expected errors.Is(err, errDefect) == true, got false (%v)", err)
	}
	// What a caller sees is the run's end: a mismatch is a defect, so the verdict
	// is Failed and the exit code 1 (FILEDO-0308). failureExitCode classifies
	// only errors that are not judgements, and is never asked about this one.
	resetRunOutcome()
	t.Cleanup(resetRunOutcome)
	err = verifyWrittenFile(context.Background(), p, sum, int64(len(payload)))
	runFailure(err)
	verdict, reason := currentRun.verdict(), currentRun.defectReason
	finishRun()
	if verdict != VerdictFailed || globalExitCode != 1 || reason != reasonVerifyMismatch {
		t.Fatalf("mismatch run: verdict=%q exit=%d reason=%q, want Failed, 1, %q", verdict, globalExitCode, reason, reasonVerifyMismatch)
	}
}

func TestCopyOneFileVerifiedMismatchRemovesPartial(t *testing.T) {
	resetRunStateForModeTest(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "dst.bin")
	payload := bytes.Repeat([]byte("CopyVerifyPayload!"), 128)
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}

	corrupted := append([]byte(nil), payload...)
	corrupted[0] ^= 0x01
	saved := openForVerify
	t.Cleanup(func() { openForVerify = saved })
	openForVerify = func(string) (verifyReader, error) {
		return &fakeVerifyReader{data: corrupted, unbuffered: true}, nil
	}

	err = copyOneFile(context.Background(), src, info, dst, fileCopyOptions{Verify: true})
	if !isVerifyMismatch(err) {
		t.Fatalf("expected verify mismatch from copyOneFile, got %v", err)
	}
	if _, statErr := os.Stat(dst); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("destination %s must not exist after verify mismatch (stat err=%v)", dst, statErr)
	}
	if _, partErr := os.Stat(dst + partialSuffix); !errors.Is(partErr, os.ErrNotExist) {
		t.Fatalf("partial %s must be removed after verify mismatch (stat err=%v)", dst+partialSuffix, partErr)
	}
}

func TestWipeFileInPlaceVerified(t *testing.T) {
	resetRunStateForModeTest(t)
	setActiveRunModes(RunModes{Verified: true})
	dir := t.TempDir()

	okFile := filepath.Join(dir, "wipe-ok.bin")
	if err := os.WriteFile(okFile, bytes.Repeat([]byte("A"), 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := wipeFileInPlace(okFile); err != nil {
		t.Fatalf("wipeFileInPlace verified happy path failed: %v", err)
	}
	if _, err := os.Stat(okFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("wiped file %s still exists", okFile)
	}

	badFile := filepath.Join(dir, "wipe-bad.bin")
	if err := os.WriteFile(badFile, bytes.Repeat([]byte("B"), 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	saved := openForVerify
	t.Cleanup(func() { openForVerify = saved })
	openForVerify = func(string) (verifyReader, error) {
		return &fakeVerifyReader{data: bytes.Repeat([]byte("Z"), 4096), unbuffered: true}, nil
	}
	err := wipeFileInPlace(badFile)
	if !isVerifyMismatch(err) {
		t.Fatalf("expected verify mismatch from wipeFileInPlace, got %v", err)
	}
}
