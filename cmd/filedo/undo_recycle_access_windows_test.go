//go:build windows

package main

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// FILEDO-0581: a Recycle Bin move Windows refuses for rights is a refusal for
// permission (exit 12) with a plain reason, never an unexplained "Not proven".
func TestShellAccessDeniedIsPermissionRefusal(t *testing.T) {
	for _, code := range []uintptr{deAccessDeniedSrc, uintptr(errAccessDenied)} {
		err := wrapShellOpError(`cannot move "C:\x.tmp" to the Recycle Bin`, code, 0, nil)
		if !errors.Is(err, errAccessDenied) || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("code %d: %v does not unwrap to access denied", code, err)
		}
		if got := failureExitCode(err); got != 12 {
			t.Fatalf("code %d: exit %d, want 12", code, got)
		}
		if !strings.Contains(err.Error(), "only an administrator") {
			t.Fatalf("code %d: message %q names no reason", code, err.Error())
		}
	}
	other := wrapShellOpError("cannot move items to the Recycle Bin", 0x7C, 0, nil)
	if errors.Is(other, errAccessDenied) {
		t.Fatalf("unrelated shell code classified as access denied: %v", other)
	}
}
