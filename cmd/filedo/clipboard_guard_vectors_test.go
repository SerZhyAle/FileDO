//go:build windows

package main

// The CLIPBOARD-GUARD 0.12 catalog vectors checked against filedo.exe's Go
// clipboard handoff (FILEDO-1752). testdata/clipboard-guard/*.json holds copies
// of the catalog's clipboard-guard/vectors files; set
// CLIPBOARD_GUARD_CATALOG_VECTORS to that catalog folder to verify byte parity
// (LF-normalized).
//
// FileDO's Go side performs only a persistent user-requested folder-path write
// (CF_UNICODETEXT, no backup, no restore, no privacy markers, no read). The
// suites that do not apply to Go are still parsed and parity-checked:
//   - backup.json (item D): N/A - Go performs no clipboard backup or transform.
//   - restore.json (item J): N/A - Go performs no conditional restore.
//   - read-order.json (item S): N/A - Go performs no exchange clipboard read.
//   - privacy.json (item I): "received" writer case applies (zero markers);
//     "secret", "transient", and all 11 reader cases are N/A.

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func clipboardGuardVector(t *testing.T, name string, into interface{}) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "clipboard-guard", name))
	if err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("CLIPBOARD_GUARD_CATALOG_VECTORS"); dir != "" {
		cat, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		lf := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }
		if !bytes.Equal(lf(cat), lf(body)) {
			t.Fatalf("the catalog's %s differs from the copy in testdata", name)
		}
	}
	if err := json.Unmarshal(body, into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestClipboardGuardVectors_CatalogParityAndGoHandoff(t *testing.T) {
	var backup struct {
		Contract string `json:"contract"`
		Cases    []struct {
			Name   string `json:"name"`
			Locked bool   `json:"locked"`
		} `json:"cases"`
	}
	clipboardGuardVector(t, "backup.json", &backup)
	if backup.Contract != "CLIPBOARD-GUARD 0.12" || len(backup.Cases) == 0 {
		t.Fatalf("backup.json contract=%q cases=%d", backup.Contract, len(backup.Cases))
	}

	var restore struct {
		Contract string `json:"contract"`
		Cases    []struct {
			Name string `json:"name"`
		} `json:"cases"`
	}
	clipboardGuardVector(t, "restore.json", &restore)
	if restore.Contract != "CLIPBOARD-GUARD 0.12" || len(restore.Cases) == 0 {
		t.Fatalf("restore.json contract=%q cases=%d", restore.Contract, len(restore.Cases))
	}

	var readOrder struct {
		Contract string `json:"contract"`
		Cases    []struct {
			Name string `json:"name"`
		} `json:"cases"`
	}
	clipboardGuardVector(t, "read-order.json", &readOrder)
	if readOrder.Contract != "CLIPBOARD-GUARD 0.12" || len(readOrder.Cases) == 0 {
		t.Fatalf("read-order.json contract=%q cases=%d", readOrder.Contract, len(readOrder.Cases))
	}

	var privacy struct {
		Contract string `json:"contract"`
		Writers  []struct {
			Name   string `json:"name"`
			Case   string `json:"case"`
			Target string `json:"target"`
			Expect struct {
				Dword0   []string `json:"dword0"`
				Present  []string `json:"present"`
				Optional []string `json:"optional"`
				Absent   []string `json:"absent"`
			} `json:"expect"`
		} `json:"writers"`
		Readers []struct {
			Name string `json:"name"`
		} `json:"readers"`
	}
	clipboardGuardVector(t, "privacy.json", &privacy)
	if privacy.Contract != "CLIPBOARD-GUARD 0.12" || len(privacy.Writers) == 0 || len(privacy.Readers) == 0 {
		t.Fatalf("privacy.json contract=%q writers=%d readers=%d", privacy.Contract, len(privacy.Writers), len(privacy.Readers))
	}

	// Section 7 item B & rule 3 pinned constants.
	if assistantClipboardOpenAttempts != 12 {
		t.Errorf("assistantClipboardOpenAttempts = %d, want 12 (CLIPBOARD-GUARD item B)", assistantClipboardOpenAttempts)
	}
	if assistantClipboardRetryDelay != 15*time.Millisecond {
		t.Errorf("assistantClipboardRetryDelay = %v, want 15ms (CLIPBOARD-GUARD item B)", assistantClipboardRetryDelay)
	}
	if assistantCFUnicodeText != 13 {
		t.Errorf("assistantCFUnicodeText = %d, want 13 (CF_UNICODETEXT)", assistantCFUnicodeText)
	}

	// Applicable vector case: privacy.json writer "received" (unmarked single-pass write).
	var foundReceived bool
	for _, w := range privacy.Writers {
		if w.Case != "received" {
			continue
		}
		foundReceived = true
		if len(w.Expect.Dword0) != 0 || len(w.Expect.Present) != 0 || len(w.Expect.Optional) != 0 {
			t.Fatalf("unexpected markers required for received case: dword0=%v present=%v optional=%v",
				w.Expect.Dword0, w.Expect.Present, w.Expect.Optional)
		}
		if len(w.Expect.Absent) != 4 {
			t.Fatalf("received case absent markers = %v, want 4 privacy markers", w.Expect.Absent)
		}
	}
	if !foundReceived {
		t.Fatal("privacy.json missing writer case \"received\"")
	}

	// Prove Go handoff performs exactly one Open -> Empty -> Set(CF_UNICODETEXT) -> Close pass
	// with UTF-16LE NUL-terminated payload and zero extra formats/markers.
	const folder = `C:\Work\Vector Test`
	var events []string
	var written []uint16
	ops := assistantClipboardOps{
		createOwner:  func() (uintptr, error) { events = append(events, "create"); return 0x10, nil },
		destroyOwner: func(uintptr) { events = append(events, "destroy") },
		open:         func(uintptr) error { events = append(events, "open"); return nil },
		close:        func() { events = append(events, "close") },
		empty:        func() error { events = append(events, "empty"); return nil },
		setUnicodeText: func(units []uint16) error {
			events = append(events, "set:CF_UNICODETEXT")
			written = append([]uint16(nil), units...)
			return nil
		},
		sleep: func(time.Duration) {},
	}
	if err := writeAssistantClipboardWithOps(folder, ops); err != nil {
		t.Fatalf("received write failed: %v", err)
	}
	wantOrder := "create,open,empty,set:CF_UNICODETEXT,close,destroy"
	if got := strings.Join(events, ","); got != wantOrder {
		t.Errorf("events = %s, want %s (no privacy markers)", got, wantOrder)
	}
	wantUnits := append(utf16.Encode([]rune(folder)), 0)
	if len(written) != len(wantUnits) {
		t.Fatalf("UTF-16 length = %d, want %d", len(written), len(wantUnits))
	}
	for i := range wantUnits {
		if written[i] != wantUnits[i] {
			t.Fatalf("UTF-16 unit %d = %#x, want %#x", i, written[i], wantUnits[i])
		}
	}

	// Locked clipboard fails after 12 x 15 ms attempts without calling Empty, Set, or Close.
	lockErr := errors.New("busy")
	opens, sleeps, empties, sets, closes := 0, 0, 0, 0, 0
	lockedOps := assistantClipboardOps{
		createOwner:    func() (uintptr, error) { return 0x20, nil },
		destroyOwner:   func(uintptr) {},
		open:           func(uintptr) error { opens++; return lockErr },
		close:          func() { closes++ },
		empty:          func() error { empties++; return nil },
		setUnicodeText: func([]uint16) error { sets++; return nil },
		sleep:          func(d time.Duration) { sleeps++ },
	}
	if err := writeAssistantClipboardWithOps(folder, lockedOps); !errors.Is(err, lockErr) {
		t.Fatalf("locked write err = %v, want %v", err, lockErr)
	}
	if opens != 12 || sleeps != 11 || empties != 0 || sets != 0 || closes != 0 {
		t.Errorf("locked write opens=%d sleeps=%d empties=%d sets=%d closes=%d, want 12/11/0/0/0",
			opens, sleeps, empties, sets, closes)
	}

	t.Logf("CLIPBOARD-GUARD 0.12 vectors parity ok: backup=%d (N/A), restore=%d (N/A), read-order=%d (N/A), privacy=%d writers/%d readers (received verified)",
		len(backup.Cases), len(restore.Cases), len(readOrder.Cases), len(privacy.Writers), len(privacy.Readers))
}
