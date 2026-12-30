//go:build windows

package shellops

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unsafe"
)

type fakeClipboardBackend struct {
	lockCount      int
	unlockCount    int
	ownerCreated   int
	ownerDestroyed int
	openAttempts   int
	openSuccesses  int
	closeCount     int
	emptyCount     int
	rawLockReads   int
	failFirstOpens int
	failAllOpens   bool
	openErr        error
	emptyErr       error
	setErr         error
	regErr         error
	sleeps         []time.Duration
	events         []string
	formats        map[uint32][]byte
	regNames       map[string]uint32
	nextRegID      uint32
}

func newFakeClipboardBackend() *fakeClipboardBackend {
	return &fakeClipboardBackend{
		formats:   make(map[uint32][]byte),
		regNames:  make(map[string]uint32),
		nextRegID: 0xC001,
	}
}

func (f *fakeClipboardBackend) LockThread() func() {
	f.lockCount++
	f.events = append(f.events, "lock")
	return func() {
		f.unlockCount++
		f.events = append(f.events, "unlock")
	}
}

func (f *fakeClipboardBackend) CreateOwner() (uintptr, error) {
	f.ownerCreated++
	f.events = append(f.events, "createOwner")
	return 0x1234, nil
}

func (f *fakeClipboardBackend) DestroyOwner(hwnd uintptr) {
	f.ownerDestroyed++
	f.events = append(f.events, "destroyOwner")
}

func (f *fakeClipboardBackend) Open(hwnd uintptr) error {
	f.openAttempts++
	f.events = append(f.events, "open")
	if f.failAllOpens || f.openAttempts <= f.failFirstOpens {
		if f.openErr != nil {
			return f.openErr
		}
		return errors.New("clipboard locked by another process")
	}
	f.openSuccesses++
	return nil
}

func (f *fakeClipboardBackend) Close() {
	f.closeCount++
	f.events = append(f.events, "close")
}

func (f *fakeClipboardBackend) Empty() error {
	f.emptyCount++
	f.events = append(f.events, "empty")
	if f.emptyErr != nil {
		return f.emptyErr
	}
	f.formats = make(map[uint32][]byte)
	return nil
}

func (f *fakeClipboardBackend) IsFormatAvailable(format uint32) bool {
	_, ok := f.formats[format]
	return ok
}

func (f *fakeClipboardBackend) RegisterFormat(name string) (uint32, error) {
	if f.regErr != nil {
		return 0, f.regErr
	}
	if id, ok := f.regNames[name]; ok {
		return id, nil
	}
	id := f.nextRegID
	f.nextRegID++
	f.regNames[name] = id
	return id, nil
}

func (f *fakeClipboardBackend) GetRawData(format uint32, maxBytes int) (int, []byte, error) {
	data, ok := f.formats[format]
	if !ok {
		return 0, nil, errors.New("format not present")
	}
	if maxBytes > 0 && len(data) > maxBytes {
		return len(data), nil, fmt.Errorf("%w: clipboard format %d size %d bytes exceeds cap %d bytes", ErrOversized, format, len(data), maxBytes)
	}
	f.rawLockReads++
	cp := make([]byte, len(data))
	copy(cp, data)
	return len(cp), cp, nil
}

func (f *fakeClipboardBackend) SetRawData(format uint32, data []byte) error {
	if f.setErr != nil {
		return f.setErr
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	f.formats[format] = cp
	f.events = append(f.events, fmt.Sprintf("set:%d", format))
	return nil
}

func (f *fakeClipboardBackend) GetHDropFiles(maxFiles int) (int, []string, error) {
	raw, ok := f.formats[CFHDrop]
	if !ok {
		return 0, nil, errors.New("CF_HDROP not present")
	}
	// Count entries before applying maxFiles cap so count reports actual entries.
	all, err := parseDropFilesBytes(raw, 0)
	if err != nil {
		return 0, nil, err
	}
	if maxFiles > 0 && len(all) > maxFiles {
		return len(all), nil, fmt.Errorf("%w: clipboard file list has %d entries, exceeds cap %d", ErrOversized, len(all), maxFiles)
	}
	return len(all), all, nil
}

func (f *fakeClipboardBackend) Sleep(d time.Duration) {
	f.sleeps = append(f.sleeps, d)
}

func indexOfEvent(events []string, target string) int {
	for i, e := range events {
		if e == target {
			return i
		}
	}
	return -1
}

func assertLifecycleOrder(t *testing.T, f *fakeClipboardBackend, expectClose bool) {
	t.Helper()
	if f.lockCount != f.unlockCount {
		t.Fatalf("lock/unlock imbalance: lock=%d unlock=%d", f.lockCount, f.unlockCount)
	}
	if f.ownerCreated != f.ownerDestroyed {
		t.Fatalf("owner imbalance: created=%d destroyed=%d", f.ownerCreated, f.ownerDestroyed)
	}
	if !expectClose {
		if f.closeCount != 0 {
			t.Fatalf("expected 0 closes, got %d", f.closeCount)
		}
		return
	}
	if f.closeCount != 1 {
		t.Fatalf("expected 1 close, got %d", f.closeCount)
	}
	closeIdx := indexOfEvent(f.events, "close")
	destroyIdx := indexOfEvent(f.events, "destroyOwner")
	unlockIdx := indexOfEvent(f.events, "unlock")
	if closeIdx < 0 || destroyIdx < 0 || unlockIdx < 0 {
		t.Fatalf("missing lifecycle events: %v", f.events)
	}
	if !(closeIdx < destroyIdx && destroyIdx < unlockIdx) {
		t.Fatalf("invalid lifecycle order: %v (want close < destroyOwner < unlock)", f.events)
	}
}

func TestClipboardTextRoundTripAndCRLF(t *testing.T) {
	fb := newFakeClipboardBackend()
	input := "line1\nline2\rline3\r\nПривет 🌍"
	want := "line1\r\nline2\r\nline3\r\nПривет 🌍"

	wres, err := WriteClipboardWithBackend(ClipboardWriteRequest{
		Text: input,
	}, fb)
	if err != nil {
		t.Fatalf("WriteClipboard failed: %v", err)
	}
	if !wres.Written || wres.Format != ClipboardFormatText || wres.ByteCount != len(want) {
		t.Fatalf("unexpected write result: %+v", wres)
	}
	assertLifecycleOrder(t, fb, true)

	// Reset event trace for read check.
	fb.events = nil
	fb.closeCount = 0
	fb.lockCount, fb.unlockCount = 0, 0
	fb.ownerCreated, fb.ownerDestroyed = 0, 0

	rres, err := ReadClipboardWithBackend(ClipboardReadRequest{Format: ClipboardFormatAuto}, fb)
	if err != nil {
		t.Fatalf("ReadClipboard auto failed: %v", err)
	}
	if rres.Empty || rres.Format != ClipboardFormatText || rres.Text != want {
		t.Fatalf("unexpected read result: %+v (want text %q)", rres, want)
	}
	if rres.SecretWarning || rres.Masked {
		t.Fatalf("unexpected secret warning on plain text: %+v", rres)
	}
	assertLifecycleOrder(t, fb, true)

	// Explicit text read matches too.
	fb.events = nil
	fb.closeCount = 0
	fb.lockCount, fb.unlockCount = 0, 0
	fb.ownerCreated, fb.ownerDestroyed = 0, 0
	rres2, err := ReadClipboardWithBackend(ClipboardReadRequest{Format: ClipboardFormatText}, fb)
	if err != nil || rres2.Text != want {
		t.Fatalf("ReadClipboard text failed: res=%+v err=%v", rres2, err)
	}
}

func TestClipboardFileListRoundTripAndPrecedence(t *testing.T) {
	if got := unsafe.Sizeof(dropFilesHeader{}); got != 20 {
		t.Fatalf("sizeof(dropFilesHeader) = %d, want 20", got)
	}

	fb := newFakeClipboardBackend()
	// Pre-populate text to prove auto read prefers CF_HDROP.
	if encoded, err := clipEncodeUTF16LE("shadowed text"); err == nil {
		fb.formats[CFUnicodeText] = encoded
	}

	files := []string{`C:\temp\alpha.txt`, `D:\data\пример файл.pdf`}
	wres, err := WriteClipboardWithBackend(ClipboardWriteRequest{
		Files: files,
	}, fb)
	if err != nil {
		t.Fatalf("WriteClipboard files failed: %v", err)
	}
	if !wres.Written || wres.Format != ClipboardFormatFiles || wres.FileCount != len(files) {
		t.Fatalf("unexpected write files result: %+v", wres)
	}
	assertLifecycleOrder(t, fb, true)

	fb.events = nil
	fb.closeCount = 0
	fb.lockCount, fb.unlockCount = 0, 0
	fb.ownerCreated, fb.ownerDestroyed = 0, 0

	rres, err := ReadClipboardWithBackend(ClipboardReadRequest{Format: ClipboardFormatAuto}, fb)
	if err != nil {
		t.Fatalf("ReadClipboard auto files failed: %v", err)
	}
	if rres.Empty || rres.Format != ClipboardFormatFiles || rres.FileCount != len(files) {
		t.Fatalf("unexpected read files result: %+v", rres)
	}
	for i := range files {
		if rres.Files[i] != files[i] {
			t.Fatalf("file[%d] = %q, want %q", i, rres.Files[i], files[i])
		}
	}

	// Reject empty list, NUL byte, and raw device path.
	if _, err := WriteClipboardWithBackend(ClipboardWriteRequest{Format: ClipboardFormatFiles}, fb); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("empty file list err = %v, want ErrInvalidTarget", err)
	}
	if _, err := WriteClipboardWithBackend(ClipboardWriteRequest{Files: []string{"C:\\a\x00b"}}, fb); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("NUL file path err = %v, want ErrInvalidTarget", err)
	}
	if _, err := WriteClipboardWithBackend(ClipboardWriteRequest{Files: []string{`\\.\PhysicalDrive0`}}, fb); !errors.Is(err, ErrRefused) {
		t.Fatalf("raw device file path err = %v, want ErrRefused", err)
	}
}

func TestParseDropFilesANSI(t *testing.T) {
	hdr := make([]byte, clipDropFilesHeaderSize)
	binary.LittleEndian.PutUint32(hdr[0:4], clipDropFilesHeaderSize)
	binary.LittleEndian.PutUint32(hdr[16:20], 0) // ANSI
	raw := append(hdr, []byte("C:\\one.txt\x00C:\\two.txt\x00\x00")...)

	got, err := parseDropFilesBytes(raw, 10)
	if err != nil {
		t.Fatalf("parseDropFilesBytes ANSI failed: %v", err)
	}
	if len(got) != 2 || got[0] != `C:\one.txt` || got[1] != `C:\two.txt` {
		t.Fatalf("unexpected ANSI files: %v", got)
	}
	if _, err := parseDropFilesBytes(raw, 1); !errors.Is(err, ErrOversized) {
		t.Fatalf("expected ErrOversized, got %v", err)
	}
}

func TestClipboardBoundedOpenRetry(t *testing.T) {
	fb := newFakeClipboardBackend()
	fb.failFirstOpens = 5

	wres, err := WriteClipboardWithBackend(ClipboardWriteRequest{Text: "retry ok"}, fb)
	if err != nil {
		t.Fatalf("expected retry success, got %v", err)
	}
	if wres.OpenAttempts != 6 || len(fb.sleeps) != 5 {
		t.Fatalf("attempts=%d sleeps=%d, want 6 and 5", wres.OpenAttempts, len(fb.sleeps))
	}
	for i, d := range fb.sleeps {
		if d != ClipboardOpenRetryDelay {
			t.Fatalf("sleep[%d] = %v, want %v", i, d, ClipboardOpenRetryDelay)
		}
	}
	assertLifecycleOrder(t, fb, true)

	// Always failing: 12 attempts, 11 sleeps, 0 closes, owner destroyed, thread unlocked.
	fb2 := newFakeClipboardBackend()
	fb2.failAllOpens = true
	_, err = ReadClipboardWithBackend(ClipboardReadRequest{}, fb2)
	if err == nil {
		t.Fatal("expected error when clipboard stays locked")
	}
	if fb2.openAttempts != ClipboardOpenAttempts || len(fb2.sleeps) != ClipboardOpenAttempts-1 {
		t.Fatalf("attempts=%d sleeps=%d, want %d and %d", fb2.openAttempts, len(fb2.sleeps), ClipboardOpenAttempts, ClipboardOpenAttempts-1)
	}
	assertLifecycleOrder(t, fb2, false)
}

func TestClipboardUTF16BoundsAndGlobalSizeCheck(t *testing.T) {
	// No trailing NUL: bounded by GlobalSize/2.
	if got := clipDecodeUTF16LE([]byte{'h', 0, 'i', 0}); got != "hi" {
		t.Fatalf("no-NUL decode = %q, want %q", got, "hi")
	}
	// Embedded NUL trims immediately.
	if got := clipDecodeUTF16LE([]byte{'a', 0, 'b', 0, 0, 0, 'z', 0}); got != "ab" {
		t.Fatalf("embedded-NUL decode = %q, want %q", got, "ab")
	}
	// Odd trailing byte safely ignored.
	if got := clipDecodeUTF16LE([]byte{'o', 0, 'k', 0, 0xFF}); got != "ok" {
		t.Fatalf("odd-size decode = %q, want %q", got, "ok")
	}
	// Zero size.
	if got := clipDecodeUTF16LE(nil); got != "" {
		t.Fatalf("zero-size decode = %q, want empty", got)
	}

	// Oversized GlobalSize rejected BEFORE GlobalLock/copy.
	fb := newFakeClipboardBackend()
	fb.formats[CFUnicodeText] = make([]byte, 200) // > 10*2+2 = 22
	_, err := ReadClipboardWithBackend(ClipboardReadRequest{
		Format:   ClipboardFormatText,
		MaxBytes: 10,
	}, fb)
	if !errors.Is(err, ErrOversized) {
		t.Fatalf("expected ErrOversized, got %v", err)
	}
	if !strings.Contains(err.Error(), "200") || !strings.Contains(err.Error(), "22") {
		t.Fatalf("expected actual vs cap in error, got %q", err.Error())
	}
	if fb.rawLockReads != 0 {
		t.Fatalf("expected 0 lock reads before oversize check, got %d", fb.rawLockReads)
	}
}

func TestClipboardOversizedCaps(t *testing.T) {
	fb := newFakeClipboardBackend()

	// Text write exceeding custom cap.
	_, err := WriteClipboardWithBackend(ClipboardWriteRequest{
		Text:     "12345678901",
		MaxBytes: 10,
	}, fb)
	if !errors.Is(err, ErrOversized) || !strings.Contains(err.Error(), "11") || !strings.Contains(err.Error(), "10") {
		t.Fatalf("unexpected text oversize err: %v", err)
	}
	if fb.openAttempts != 0 {
		t.Fatalf("clipboard should not open on oversized write, got %d", fb.openAttempts)
	}

	// MaxBytes above 16 MiB ceiling.
	_, err = ReadClipboardWithBackend(ClipboardReadRequest{
		MaxBytes: MaxClipboardBytesCeiling + 1,
	}, fb)
	if !errors.Is(err, ErrOversized) {
		t.Fatalf("expected ErrOversized for >16MiB ceiling, got %v", err)
	}

	// File list write exceeding cap.
	_, err = WriteClipboardWithBackend(ClipboardWriteRequest{
		Files:    []string{`C:\a`, `C:\b`, `C:\c`},
		MaxFiles: 2,
	}, fb)
	if !errors.Is(err, ErrOversized) || !strings.Contains(err.Error(), "3") || !strings.Contains(err.Error(), "2") {
		t.Fatalf("unexpected file list write oversize err: %v", err)
	}

	// File list read exceeding cap.
	fb.formats[CFHDrop] = encodeDropFilesBytes([]string{`C:\a`, `C:\b`, `C:\c`})
	_, err = ReadClipboardWithBackend(ClipboardReadRequest{
		Format:   ClipboardFormatFiles,
		MaxFiles: 2,
	}, fb)
	if !errors.Is(err, ErrOversized) || !strings.Contains(err.Error(), "3") || !strings.Contains(err.Error(), "2") {
		t.Fatalf("unexpected file list read oversize err: %v", err)
	}
}

func TestClipboardSecretGuardModes(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		wantCat  string
		secretID string
	}{
		{
			name:     "PEM private key",
			text:     "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAtest\n-----END RSA PRIVATE KEY-----",
			wantCat:  "pem_private_key",
			secretID: "MIIEowIBAAKCAQEAtest",
		},
		{
			name:     "AWS access key",
			text:     "key=AKIAIOSFODNN7EXAMPLE",
			wantCat:  "aws_access_key",
			secretID: "AKIAIOSFODNN7EXAMPLE",
		},
		{
			name:     "GitHub token",
			text:     "ghp_abcdefghijklmnopqrstuvwxyz123456",
			wantCat:  "github_token",
			secretID: "ghp_abcdefghijklmnopqrstuvwxyz123456",
		},
		{
			name:     "JWT token",
			text:     "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
			wantCat:  "jwt_token",
			secretID: "dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		},
		{
			name:     "Bearer token",
			text:     "Authorization: Bearer supersecrettoken12345",
			wantCat:  "bearer_token",
			secretID: "supersecrettoken12345",
		},
		{
			name:     "API token",
			text:     "sk-1234567890abcdef1234567890",
			wantCat:  "api_token",
			secretID: "sk-1234567890abcdef1234567890",
		},
		{
			name:     "Password assignment",
			text:     "password: MyUltraSecretValue99",
			wantCat:  "password_assignment",
			secretID: "MyUltraSecretValue99",
		},
		{
			name:     "URL credential via cmdmask",
			text:     "https://alice:TopSecretPass42@example.com/api",
			wantCat:  "credential_pattern",
			secretID: "TopSecretPass42",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fb := newFakeClipboardBackend()

			// Default mode (warn) allows write with warning and category.
			wres, err := WriteClipboardWithBackend(ClipboardWriteRequest{Text: tc.text}, fb)
			if err != nil {
				t.Fatalf("warn write failed: %v", err)
			}
			if !wres.SecretWarning || wres.SecretCategory != tc.wantCat {
				t.Fatalf("warn write: warning=%v cat=%q, want true/%q", wres.SecretWarning, wres.SecretCategory, tc.wantCat)
			}

			// Refuse write does not touch clipboard and never leaks secret in error.
			fbRefuse := newFakeClipboardBackend()
			_, err = WriteClipboardWithBackend(ClipboardWriteRequest{
				Text:       tc.text,
				SecretMode: SecretModeRefuse,
			}, fbRefuse)
			if !errors.Is(err, ErrSecretDetected) {
				t.Fatalf("refuse write err = %v, want ErrSecretDetected", err)
			}
			if strings.Contains(err.Error(), tc.secretID) {
				t.Fatalf("refuse write leaked secret in error: %q", err.Error())
			}
			if fbRefuse.openAttempts != 0 {
				t.Fatalf("refuse write opened clipboard %d times", fbRefuse.openAttempts)
			}

			// Refuse read returns empty text and never leaks secret in error.
			rRefuse, err := ReadClipboardWithBackend(ClipboardReadRequest{
				SecretMode: SecretModeRefuse,
			}, fb)
			if !errors.Is(err, ErrSecretDetected) {
				t.Fatalf("refuse read err = %v, want ErrSecretDetected", err)
			}
			if strings.Contains(err.Error(), tc.secretID) {
				t.Fatalf("refuse read leaked secret in error: %q", err.Error())
			}
			if rRefuse.Text != "" || !rRefuse.SecretWarning {
				t.Fatalf("refuse read result unexpected: textLen=%d warning=%v", len(rRefuse.Text), rRefuse.SecretWarning)
			}

			// Mask read redacts secret value without mutating clipboard.
			before := append([]byte(nil), fb.formats[CFUnicodeText]...)
			rMask, err := ReadClipboardWithBackend(ClipboardReadRequest{
				SecretMode: SecretModeMask,
			}, fb)
			if err != nil {
				t.Fatalf("mask read failed: %v", err)
			}
			if !rMask.Masked || !rMask.SecretWarning {
				t.Fatalf("mask read flags unexpected: masked=%v warning=%v", rMask.Masked, rMask.SecretWarning)
			}
			if strings.Contains(rMask.Text, tc.secretID) {
				t.Fatalf("mask read failed to redact secret: %q", rMask.Text)
			}
			if string(before) != string(fb.formats[CFUnicodeText]) {
				t.Fatal("mask read mutated clipboard contents")
			}

			// Mask write is rejected (read-only mode).
			if _, err := WriteClipboardWithBackend(ClipboardWriteRequest{
				Text:       tc.text,
				SecretMode: SecretModeMask,
			}, fb); !errors.Is(err, ErrInvalidTarget) {
				t.Fatalf("mask write err = %v, want ErrInvalidTarget", err)
			}
		})
	}
}

func TestClipboardPrivacyFormatsSinglePass(t *testing.T) {
	fbPlain := newFakeClipboardBackend()
	wPlain, err := WriteClipboardWithBackend(ClipboardWriteRequest{Text: "hello"}, fbPlain)
	if err != nil {
		t.Fatalf("plain write failed: %v", err)
	}
	if len(wPlain.PrivacyFormats) != 0 || len(fbPlain.regNames) != 0 {
		t.Fatalf("expected no privacy formats when Private=false, got %v / %v", wPlain.PrivacyFormats, fbPlain.regNames)
	}

	fbPriv := newFakeClipboardBackend()
	wPriv, err := WriteClipboardWithBackend(ClipboardWriteRequest{
		Text:    "password=SensitiveValue1",
		Private: true,
	}, fbPriv)
	if err != nil {
		t.Fatalf("private write failed: %v", err)
	}
	if !wPriv.Private || len(wPriv.PrivacyFormats) != 4 {
		t.Fatalf("unexpected privacy write metadata: %+v", wPriv)
	}
	if fbPriv.openSuccesses != 1 || fbPriv.emptyCount != 1 || fbPriv.closeCount != 1 {
		t.Fatalf("expected single atomic pass, got open=%d empty=%d close=%d", fbPriv.openSuccesses, fbPriv.emptyCount, fbPriv.closeCount)
	}
	assertLifecycleOrder(t, fbPriv, true)

	wantValues := map[string]uint32{
		ClipboardFormatHistoryExclude: 0,
		ClipboardFormatCloudExclude:   0,
		ClipboardFormatMonitorExclude: 0,
		ClipboardFormatViewerIgnore:   1,
	}
	for name, wantVal := range wantValues {
		id, ok := fbPriv.regNames[name]
		if !ok {
			t.Fatalf("privacy format %q was not registered", name)
		}
		raw, ok := fbPriv.formats[id]
		if !ok || len(raw) != 4 {
			t.Fatalf("privacy format %q missing or wrong length: %d", name, len(raw))
		}
		if gotVal := binary.LittleEndian.Uint32(raw); gotVal != wantVal {
			t.Fatalf("privacy format %q = %d, want %d", name, gotVal, wantVal)
		}
	}
}

func TestClipboardClearAndDryRun(t *testing.T) {
	fb := newFakeClipboardBackend()

	// Write dry-run never touches clipboard.
	wd, err := WriteClipboardWithBackend(ClipboardWriteRequest{
		Text:    "preview text",
		Private: true,
		DryRun:  true,
	}, fb)
	if err != nil {
		t.Fatalf("write dry-run failed: %v", err)
	}
	if !wd.DryRun || wd.Written || fb.openAttempts != 0 || len(wd.PrivacyFormats) != 4 {
		t.Fatalf("unexpected write dry-run result: %+v opens=%d", wd, fb.openAttempts)
	}

	// Write for real, then clear dry-run leaves data intact.
	if _, err := WriteClipboardWithBackend(ClipboardWriteRequest{Text: "real"}, fb); err != nil {
		t.Fatalf("real write failed: %v", err)
	}
	fb.openAttempts = 0
	cd, err := ClearClipboardWithBackend(ClipboardClearRequest{DryRun: true}, fb)
	if err != nil {
		t.Fatalf("clear dry-run failed: %v", err)
	}
	if !cd.DryRun || cd.Cleared || fb.openAttempts != 0 {
		t.Fatalf("unexpected clear dry-run result: %+v opens=%d", cd, fb.openAttempts)
	}

	// Clear for real empties clipboard.
	fb.events = nil
	fb.closeCount = 0
	fb.lockCount, fb.unlockCount = 0, 0
	fb.ownerCreated, fb.ownerDestroyed = 0, 0
	cr, err := ClearClipboardWithBackend(ClipboardClearRequest{}, fb)
	if err != nil {
		t.Fatalf("clear failed: %v", err)
	}
	if !cr.Cleared || cr.DryRun {
		t.Fatalf("unexpected clear result: %+v", cr)
	}
	assertLifecycleOrder(t, fb, true)

	// Subsequent read reports empty.
	rr, err := ReadClipboardWithBackend(ClipboardReadRequest{}, fb)
	if err != nil {
		t.Fatalf("read after clear failed: %v", err)
	}
	if !rr.Empty || rr.Format != ClipboardFormatEmpty {
		t.Fatalf("expected empty clipboard after clear, got %+v", rr)
	}
}

func TestClipboardValidationAndBackendSwap(t *testing.T) {
	fb := newFakeClipboardBackend()
	restore := SetClipboardBackend(fb)
	defer restore()

	if _, err := WriteClipboard(ClipboardWriteRequest{Text: "via global seam"}); err != nil {
		t.Fatalf("WriteClipboard via seam failed: %v", err)
	}
	rr, err := ReadClipboard(ClipboardReadRequest{})
	if err != nil || rr.Text != "via global seam" {
		t.Fatalf("ReadClipboard via seam: res=%+v err=%v", rr, err)
	}

	// Invalid format / mode / conflicting fields.
	if _, err := ReadClipboard(ClipboardReadRequest{Format: "image"}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("invalid read format err = %v", err)
	}
	if _, err := ReadClipboard(ClipboardReadRequest{SecretMode: "ignore"}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("invalid secret mode err = %v", err)
	}
	if _, err := WriteClipboard(ClipboardWriteRequest{Format: ClipboardFormatText, Files: []string{`C:\a`}}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("conflicting text+files err = %v", err)
	}
	if _, err := WriteClipboard(ClipboardWriteRequest{Format: ClipboardFormatFiles, Text: "x", Files: []string{`C:\a`}}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("conflicting files+text err = %v", err)
	}
	if _, err := WriteClipboard(ClipboardWriteRequest{Text: "bad\x00nul"}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("NUL text err = %v", err)
	}
}
