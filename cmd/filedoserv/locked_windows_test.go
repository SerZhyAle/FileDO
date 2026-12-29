//go:build windows

package main

import (
	"context"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"filedo/diskindex"
	"filedo/diskvolume"
	"filedo/servwire"
	"filedo/shadowcopy"

	"golang.org/x/sys/windows"
)

// lockedSet is a service whose keeper gives "copies" that are the volume of the
// test folder itself: a file in such a copy is the live file.
func lockedSet(t *testing.T) (*volumeSet, string) {
	t.Helper()
	dir := t.TempDir()
	calls := shadowCalls{
		volume: func(string) (string, error) { return "v", nil },
		make: func(root string) (shadowcopy.Copy, error) {
			return shadowcopy.Copy{ID: "{1}", Volume: "v", Device: filepath.VolumeName(root), Made: time.Now()}, nil
		},
		list:   func(string) ([]shadowcopy.Copy, error) { return nil, nil },
		remove: func(string) error { return nil },
		space:  func(string) (shadowcopy.Space, error) { return shadowcopy.Space{Free: 1 << 40}, nil },
	}
	data := filepath.Join(dir, "own-data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	return &volumeSet{
		data: data, questions: testLog(t, &at),
		shadows: newKeeper(t.TempDir(), calls, time.Now, t.Logf),
	}, dir
}

func noReader(t *testing.T, v *volumeSet) {
	t.Helper()
	v.shadows.mu.Lock()
	defer v.shadows.mu.Unlock()
	for _, h := range v.shadows.held {
		if h.readers != 0 {
			t.Errorf("%d readers stay with the keeper", h.readers)
		}
	}
	if n := v.streams.Load(); n != 0 {
		t.Errorf("%d streams stay counted", n)
	}
}

func put(t *testing.T, path, text string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func openAttributes(t *testing.T, path string, share uint32, access uint32) windows.Handle {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, access, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// request names a file as filedo does: by what its own handle says.
func request(t *testing.T, path string) *servwire.Request {
	t.Helper()
	h := openAttributes(t, path, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_READ_ATTRIBUTES)
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		t.Fatal(err)
	}
	id, err := diskvolume.IDOf(h)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Minute)
	return &servwire.Request{Op: servwire.OpLockedFile, Volume: info.VolumeSerialNumber, FileID: hex.EncodeToString(id[:]), NotBefore: &at}
}

// access sets the list, or the label, of a file from its SDDL.
func access(t *testing.T, path, sddl string, what windows.SECURITY_INFORMATION) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	var dacl, sacl *windows.ACL
	if what&windows.LABEL_SECURITY_INFORMATION != 0 {
		sacl, _, err = sd.SACL()
	} else {
		dacl, _, err = sd.DACL()
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, what, nil, nil, dacl, sacl); err != nil {
		t.Fatal(err)
	}
}

const protectedList = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION

// lists returns the SDDL of "only the user" and of "the user and everyone": a
// token restricted to Everyone may read the second only.
func lists(t *testing.T) (mine, open string) {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	mine = "D:P(A;;FA;;;" + u.User.Sid.String() + ")"
	return mine, mine + "(A;;FA;;;WD)"
}

// testToken is an impersonation token of this process, restricted to Everyone
// or lowered to low integrity.
func testToken(t *testing.T, restricted, low bool) windows.Token {
	t.Helper()
	var own windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY, &own); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { own.Close() })
	if restricted {
		everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
		if err != nil {
			t.Fatal(err)
		}
		sids := [1]windows.SIDAndAttributes{{Sid: everyone}}
		var made windows.Token
		r, _, err := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken").Call(
			uintptr(own), 0, 0, 0, 0, 0, 1, uintptr(unsafe.Pointer(&sids[0])), uintptr(unsafe.Pointer(&made)))
		if r == 0 {
			t.Fatal(err)
		}
		t.Cleanup(func() { made.Close() })
		own = made
	}
	var token windows.Token
	if err := windows.DuplicateTokenEx(own, windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT, nil,
		windows.SecurityImpersonation, windows.TokenImpersonation, &token); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { token.Close() })
	if low {
		sid, err := windows.CreateWellKnownSid(windows.WinLowLabelSid)
		if err != nil {
			t.Fatal(err)
		}
		label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: sid, Attributes: windows.SE_GROUP_INTEGRITY}}
		if err := windows.SetTokenInformation(token, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size()); err != nil {
			t.Fatal(err)
		}
	}
	return token
}

// copyIs makes another file stand for the contents of the shadow copy.
func copyIs(v *volumeSet, path string) {
	v.lockedFacts = &lockedFacts{root: diskvolume.FixedRoot, openCopy: func(_, _ string, _ diskindex.ID, access uint32) (windows.Handle, error) {
		p, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return windows.InvalidHandle, err
		}
		return windows.CreateFile(p, access, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	}}
}

// ask gives the refusal, or "" and the bytes, and closes the answer.
func ask(t *testing.T, v *volumeSet, req *servwire.Request, caller windows.Token) (string, string) {
	t.Helper()
	a := v.handle(context.Background(), req, caller)
	if !a.OK {
		if a.Body != nil || a.File != nil {
			t.Fatalf("a refusal carries a file: %+v", a)
		}
		return a.Refusal, ""
	}
	data, err := io.ReadAll(a.Body)
	if err != nil || int64(len(data)) != a.File.Size || a.File.CopiedAt.IsZero() || a.File.Modified.IsZero() {
		t.Fatalf("%d bytes of %+v, %v", len(data), a.File, err)
	}
	if err := a.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return "", string(data)
}

func TestLockedAccess(t *testing.T) {
	v, dir := lockedSet(t)
	mine, open := lists(t)
	caller := testToken(t, true, false)

	denied := put(t, filepath.Join(dir, "denied"), "d")
	access(t, denied, mine, protectedList)
	allowed := put(t, filepath.Join(dir, "allowed"), "a")
	access(t, allowed, open, protectedList)
	below := put(t, filepath.Join(dir, "closed-folder", "below"), "b")
	access(t, below, open, protectedList)
	access(t, filepath.Dir(below), mine, protectedList)

	for _, c := range []struct{ path, refusal, data string }{
		{denied, servwire.RefusalNotAllowed, ""},
		{allowed, "", "a"},
		{below, "", "b"}, // Windows asks the file, not the folders above it
	} {
		if refusal, data := ask(t, v, request(t, c.path), caller); refusal != c.refusal || data != c.data {
			t.Errorf("%s: %q %q", filepath.Base(c.path), refusal, data)
		}
	}

	// Locked and read from the copy; rights of the live file and of the copy.
	req := request(t, allowed)
	copyIs(v, put(t, filepath.Join(dir, "old"), "old"))
	access(t, filepath.Join(dir, "old"), open, protectedList)
	lock := openAttributes(t, allowed, 0, windows.GENERIC_READ)
	if refusal, data := ask(t, v, req, caller); refusal != "" || data != "old" {
		t.Errorf("a locked file: %q %q", refusal, data)
	}
	windows.CloseHandle(lock)
	access(t, allowed, mine, protectedList)
	if refusal, _ := ask(t, v, req, caller); refusal != servwire.RefusalNotAllowed {
		t.Errorf("rights taken away after the copy: %q", refusal)
	}
	access(t, allowed, open, protectedList)
	access(t, filepath.Join(dir, "old"), mine, protectedList)
	if refusal, _ := ask(t, v, req, caller); refusal != servwire.RefusalNotAllowed {
		t.Errorf("rights narrower in the copy: %q", refusal)
	}
	noReader(t, v)
}

func TestLockedIntegrityLabel(t *testing.T) {
	v, dir := lockedSet(t)
	low := testToken(t, false, true)
	plain := put(t, filepath.Join(dir, "plain"), "p")
	if refusal, _ := ask(t, v, request(t, plain), low); refusal != "" {
		t.Errorf("a low caller reads an unlabelled file: %q", refusal)
	}
	labelled := put(t, filepath.Join(dir, "labelled"), "l")
	_, open := lists(t)
	access(t, labelled, open, protectedList) // the label needs WRITE_OWNER
	access(t, labelled, "S:(ML;;NR;;;ME)", windows.LABEL_SECURITY_INFORMATION)
	if refusal, _ := ask(t, v, request(t, labelled), low); refusal != servwire.RefusalNotAllowed {
		t.Errorf("a higher label with no-read-up: %q", refusal)
	}
	if refusal, _ := ask(t, v, request(t, labelled), testToken(t, false, false)); refusal != "" {
		t.Errorf("the same label for a medium caller: %q", refusal)
	}
	noReader(t, v)
}

func TestLockedRefused(t *testing.T) {
	v, dir := lockedSet(t)
	caller := testToken(t, false, false)
	refused := func(name string, req *servwire.Request) {
		t.Helper()
		if refusal, _ := ask(t, v, req, caller); refusal != servwire.RefusalNotAllowed {
			t.Errorf("%s: %q", name, refusal)
		}
	}
	file := put(t, filepath.Join(dir, "file"), "f")
	refused("a folder", request(t, dir))
	gone := request(t, file)
	gone.FileID = "ffffffffffffffffffffffffffffff7f"
	refused("a file that is not there", gone)
	unknown := request(t, file)
	unknown.Volume++
	refused("an unknown volume", unknown)
	refused("a closed folder", request(t, put(t, filepath.Join(dir, "Microsoft", "Credentials", "c"), "c")))
	refused("the service's own data", request(t, put(t, filepath.Join(v.data, "shadow.json"), "s")))
	other := filepath.Join(dir, "other-name")
	if err := os.Link(filepath.Join(dir, "Microsoft", "Credentials", "c"), other); err != nil {
		t.Fatal(err)
	}
	refused("another name of a closed file", request(t, other))
	refused("the user's hive", request(t, put(t, filepath.Join(dir, "NTUSER.DAT"), "x")))
	if err := os.Link(filepath.Join(dir, "NTUSER.DAT"), filepath.Join(dir, "plain-name")); err != nil {
		t.Fatal(err)
	}
	refused("another name of the user's hive", request(t, filepath.Join(dir, "plain-name")))
	refused("a hive under any name", request(t, put(t, filepath.Join(dir, "settings.bin"), "regf and more")))
	for _, text := range []string{"", "reg", "no regf at the start"} {
		if refusal, data := ask(t, v, request(t, put(t, filepath.Join(dir, "no-hive"), text)), caller); refusal != "" || data != text {
			t.Errorf("%q, not a hive: %q %q", text, refusal, data)
		}
	}
	noReader(t, v)
}

func TestLockedOwnDataNormalized(t *testing.T) {
	v, dir := lockedSet(t)
	caller := testToken(t, false, false)

	realData := filepath.Join(dir, "long-own-data-folder")
	if err := os.MkdirAll(realData, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := put(t, filepath.Join(realData, "shadow.json"), "s")
	plain := put(t, filepath.Join(dir, "plain.txt"), "p")

	// Directory junction pointing at the real data folder.
	juncData := filepath.Join(dir, "data-junction")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", juncData, realData).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	v.data = juncData
	if refusal, _ := ask(t, v, request(t, secret), caller); refusal != servwire.RefusalNotAllowed {
		t.Errorf("junction own data: %q", refusal)
	}
	if refusal, data := ask(t, v, request(t, plain), caller); refusal != "" || data != "p" {
		t.Errorf("ordinary file with junction data folder: %q %q", refusal, data)
	}

	// 8.3 short path when the volume generates short names.
	src, err := windows.UTF16PtrFromString(realData)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 32<<10)
	if n, err := windows.GetShortPathName(src, &buf[0], uint32(len(buf))); err == nil && n > 0 && n < uint32(len(buf)) {
		if shortData := windows.UTF16ToString(buf[:n]); !strings.EqualFold(shortData, realData) {
			v.data = shortData
			if refusal, _ := ask(t, v, request(t, secret), caller); refusal != servwire.RefusalNotAllowed {
				t.Errorf("8.3 own data (%s): %q", shortData, refusal)
			}
			if refusal, data := ask(t, v, request(t, plain), caller); refusal != "" || data != "p" {
				t.Errorf("ordinary file with 8.3 data folder: %q %q", refusal, data)
			}
		}
	}

	// Unresolvable or non-folder data path must fail closed.
	for name, bad := range map[string]string{
		"missing":    filepath.Join(dir, "does-not-exist"),
		"plain file": plain,
		"empty":      "",
	} {
		v.data = bad
		if refusal, _ := ask(t, v, request(t, plain), caller); refusal != servwire.RefusalNotAllowed {
			t.Errorf("%s data folder: %q", name, refusal)
		}
	}
	noReader(t, v)
}

func TestLockedRules(t *testing.T) {
	data := `\ProgramData\FileDOServ`
	for _, rel := range []string{
		`\Windows\System32\config\SAM`,
		`\Windows\NTDS\ntds.dit`,
		`\Users\a\AppData\Roaming\Microsoft\Protect\k`,
		`\Users\a\AppData\Local\Microsoft\Credentials\k`,
		`\Users\a\AppData\Local\Microsoft\Vault\k`,
		`\ProgramData\Microsoft\Crypto\RSA\k`,
		`\programdata\filedoserv\index.bin`,
		`\Users\a\NTUSER.DAT`,
		`\Users\a\ntuser.dat.LOG1`,
		`\Users\a\NTUSER.DAT{972cbeae-6a59-11f1-9b58-010101010000}.TM.blf`,
		`\Users\a\AppData\Local\Microsoft\Windows\UsrClass.dat`,
		`\Windows\ServiceProfiles\LocalService\NTUSER.DAT`,
		`\Windows\AppCompat\Programs\Amcache.hve`,
	} {
		if !closedPlace(rel, data) {
			t.Errorf("open: %s", rel)
		}
	}
	for _, rel := range []string{`\Users\a\ntuser.ini`, `\Users\a\NTUSER.DAT-notes\a.txt`, `\Users\a\my-ntuser.dat`} {
		if closedPlace(rel, data) {
			t.Errorf("closed: %s", rel)
		}
	}
	if closedPlace(`\Users\a\Documents\a.txt`, data) || !closedPlace(`\a`, "") || !closedPlace(`\a`, `C:\ProgramData\FileDOServ`) {
		t.Error("an ordinary file, or an unknown/unnormalized data folder")
	}
	for name, attr := range map[string]uint32{
		"folder": windows.FILE_ATTRIBUTE_DIRECTORY, "link": windows.FILE_ATTRIBUTE_REPARSE_POINT,
		"encrypted": windows.FILE_ATTRIBUTE_ENCRYPTED, "offline": windows.FILE_ATTRIBUTE_OFFLINE,
		"cloud, on open": attrRecallOnOpen, "cloud, on read": attrRecallOnDataAccess,
	} {
		if attr&attrRefused == 0 {
			t.Errorf("%s is not refused", name)
		}
	}
}

func TestLockedBusyAndLog(t *testing.T) {
	v, dir := lockedSet(t)
	caller := testToken(t, false, false)
	req := request(t, put(t, filepath.Join(dir, "file"), "f"))
	first, second := v.handle(context.Background(), req, caller), v.handle(context.Background(), req, caller)
	if !first.OK || !second.OK {
		t.Fatalf("%+v %+v", first, second)
	}
	if refusal, _ := ask(t, v, req, caller); refusal != servwire.RefusalBusy {
		t.Errorf("a third file: %q", refusal)
	}
	first.Body.Close()
	first.Body.Close() // counted out once
	if refusal, _ := ask(t, v, req, caller); refusal != "" {
		t.Errorf("after one was closed: %q", refusal)
	}
	second.Body.Close()
	noReader(t, v)
	v.questions = nil
	if refusal, _ := ask(t, v, req, caller); refusal != servwire.RefusalFailed {
		t.Errorf("without the log: %q", refusal)
	}
	noReader(t, v)
}

func TestLockedThroughTheChannel(t *testing.T) {
	v, dir := lockedSet(t)
	req := request(t, put(t, filepath.Join(dir, "file"), "contents"))
	self := windows.GetCurrentProcessToken()
	u, err := self.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	name := `\\.\pipe\filedoserv-locked-test-` + filepath.Base(filepath.Dir(dir))
	l, err := servwire.ListenForTest(name, u.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	served := make(chan error, 1)
	go func() { served <- (&servwire.Server{Handle: v.handle, Refused: v.refused}).Serve(ctx, l) }()
	c := servwire.NewClientAt(name, func() (uint32, error) { return uint32(os.Getpid()), nil })
	_, r, err := c.LockedFile(ctx, *req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(r)
	r.Close()
	if err != nil || string(data) != "contents" {
		t.Errorf("%q %v", data, err)
	}
	cancel()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	noReader(t, v)
}
