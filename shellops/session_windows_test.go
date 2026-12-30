//go:build windows

package shellops

import (
	"errors"
	"strings"
	"testing"
)

func saveSessionSeams(t *testing.T) {
	t.Helper()
	origPID := sessionCurrentPIDFn
	origProc := sessionProcessIDToSessionIDFn
	origActive := sessionActiveConsoleSessionFn
	t.Cleanup(func() {
		sessionCurrentPIDFn = origPID
		sessionProcessIDToSessionIDFn = origProc
		sessionActiveConsoleSessionFn = origActive
	})
}

func TestSessionInfoLiveSmoke(t *testing.T) {
	st := SessionInfo()
	if !st.InteractiveDesktop && st.HeadlessWarning == "" {
		t.Fatalf("non-interactive live SessionInfo missing headlessWarning: %+v", st)
	}
	if st.InteractiveDesktop && (st.SessionID == 0 || st.SessionID != st.ActiveConsoleSessionID) {
		t.Fatalf("inconsistent interactive SessionInfo: %+v", st)
	}
}

func TestSessionInfoInteractive(t *testing.T) {
	saveSessionSeams(t)
	sessionCurrentPIDFn = func() uint32 { return 1234 }
	sessionProcessIDToSessionIDFn = func(pid uint32) (uint32, error) {
		if pid != 1234 {
			t.Fatalf("unexpected pid %d", pid)
		}
		return 2, nil
	}
	sessionActiveConsoleSessionFn = func() uint32 { return 2 }

	st := SessionInfo()
	if !st.InteractiveDesktop || st.SessionID != 2 || st.ActiveConsoleSessionID != 2 || st.HeadlessWarning != "" {
		t.Fatalf("unexpected interactive status: %+v", st)
	}
}

func TestSessionInfoSessionZero(t *testing.T) {
	saveSessionSeams(t)
	sessionCurrentPIDFn = func() uint32 { return 100 }
	sessionProcessIDToSessionIDFn = func(uint32) (uint32, error) { return 0, nil }
	sessionActiveConsoleSessionFn = func() uint32 { return 1 }

	st := SessionInfo()
	if st.InteractiveDesktop {
		t.Fatalf("Session 0 must not be interactive: %+v", st)
	}
	if !strings.Contains(st.HeadlessWarning, "Session 0") {
		t.Fatalf("expected Session 0 warning, got %q", st.HeadlessWarning)
	}
}

func TestSessionInfoDetachedConsole(t *testing.T) {
	saveSessionSeams(t)
	sessionCurrentPIDFn = func() uint32 { return 100 }
	sessionProcessIDToSessionIDFn = func(uint32) (uint32, error) { return 1, nil }
	sessionActiveConsoleSessionFn = func() uint32 { return NoActiveConsoleSessionID }

	st := SessionInfo()
	if st.InteractiveDesktop {
		t.Fatalf("detached console must not be interactive: %+v", st)
	}
	if !strings.Contains(st.HeadlessWarning, "0xFFFFFFFF") {
		t.Fatalf("expected detached console warning, got %q", st.HeadlessWarning)
	}
}

func TestSessionInfoMismatch(t *testing.T) {
	saveSessionSeams(t)
	sessionCurrentPIDFn = func() uint32 { return 100 }
	sessionProcessIDToSessionIDFn = func(uint32) (uint32, error) { return 3, nil }
	sessionActiveConsoleSessionFn = func() uint32 { return 1 }

	st := SessionInfo()
	if st.InteractiveDesktop {
		t.Fatalf("mismatched session must not be interactive: %+v", st)
	}
	if !strings.Contains(st.HeadlessWarning, "differs") {
		t.Fatalf("expected mismatch warning, got %q", st.HeadlessWarning)
	}
}

func TestSessionInfoLookupError(t *testing.T) {
	saveSessionSeams(t)
	sessionCurrentPIDFn = func() uint32 { return 100 }
	sessionProcessIDToSessionIDFn = func(uint32) (uint32, error) { return 0, errors.New("boom") }
	sessionActiveConsoleSessionFn = func() uint32 { return 1 }

	st := SessionInfo()
	if st.InteractiveDesktop {
		t.Fatalf("lookup error must not be interactive: %+v", st)
	}
	if !strings.Contains(st.HeadlessWarning, "boom") {
		t.Fatalf("expected error detail in warning, got %q", st.HeadlessWarning)
	}
}
