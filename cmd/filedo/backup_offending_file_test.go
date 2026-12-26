package main

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"filedo/backupzip"
)

func TestBackupOffendingFile(t *testing.T) {
	held := &os.PathError{Op: "open", Path: `C:\data\busy.bin`, Err: errSharingViolation}
	got := failureDetails(backupOffendingFile(fmt.Errorf("pack: %w", held)))
	if got["reason"] != reasonFileInUse || got["file"] != `C:\data\busy.bin` {
		t.Fatalf("in use: %v", got)
	}

	long := &os.PathError{Op: "open", Path: `\\?\UNC\srv\share\a.bin`, Err: errLockViolation}
	if got := failureDetails(backupOffendingFile(long)); got["file"] != `\\srv\share\a.bin` {
		t.Fatalf("long-path prefix: %v", got)
	}

	other := errors.New("something else")
	if backupOffendingFile(other) != other {
		t.Fatal("an unrelated error must pass unchanged")
	}
	if leftOutToken(backupzip.LeftOutChanged) != reasonFileChanged || leftOutToken(backupzip.LeftOutInUse) != reasonFileInUse {
		t.Fatal("left-out tokens")
	}
}
