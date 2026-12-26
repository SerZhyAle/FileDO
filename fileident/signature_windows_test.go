//go:build windows

package fileident

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestTrustState(t *testing.T) {
	for code, want := range trustResults {
		if state, _ := trustState(code); state != want.state {
			t.Errorf("0x%08X: %s, want %s", code, state, want.state)
		}
	}
	for code, want := range map[uint32]string{
		0:                                   SignatureValid,
		uint32(windows.TRUST_E_NOSIGNATURE): SignatureNotSigned,
		uint32(windows.TRUST_E_BAD_DIGEST):  SignatureNotValid,
		uint32(windows.CERT_E_EXPIRED):      SignatureNotValid,
		uint32(windows.TRUST_E_SUBJECT_FORM_UNKNOWN): SignatureCouldNotVerify,
		uint32(windows.CRYPT_E_SECURITY_SETTINGS):    SignatureCouldNotVerify,
		0x8BADF00D: SignatureCouldNotVerify,
	} {
		state, why := trustState(code)
		if state != want || (state == SignatureCouldNotVerify && why == "") {
			t.Errorf("0x%08X: %s (%q), want %s", code, state, why, want)
		}
	}
}

func TestExplorer(t *testing.T) {
	s := readSignature(filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"))
	t.Log(s)
	// Windows builds differ in whether explorer.exe also carries a signature inside.
	if s.State != SignatureValid || s.Signer != "Microsoft Windows" || s.Revocation != revocationNotChecked {
		t.Fatalf("explorer.exe: %+v", s)
	}
}

func TestCatalogSignature(t *testing.T) {
	found, err := filepath.Glob(filepath.Join(os.Getenv("SystemRoot"), "System32", "*.exe"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range found {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		inside := hasCertificateTable(file)
		file.Close()
		if inside {
			continue
		}
		s := readSignature(path)
		t.Log(path, s)
		if s.State != SignatureValid || s.Source != sourceCatalog || s.Signer == "" {
			t.Fatalf("%s: %+v", path, s)
		}
		return
	}
	t.Skip("no system program without a signature inside it here")
}

func TestUnsigned(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if s := readSignature(exe); s.State != SignatureNotSigned {
		t.Fatalf("the test program: %+v", s)
	}
}

func TestChangedSignedFile(t *testing.T) {
	var data []byte
	for _, path := range []string{
		filepath.Join(os.Getenv("ProgramFiles"), "PowerShell", "7", "pwsh.exe"),
		filepath.Join(os.Getenv("SystemRoot"), "System32", "ntoskrnl.exe"),
	} {
		if s := readSignature(path); s.State == SignatureValid && s.Source == sourceEmbedded {
			t.Log(path, s)
			var err error
			if data, err = os.ReadFile(path); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if data == nil {
		t.Skip("no file with a signature inside it here")
	}
	data[len(data)/2] ^= 1
	s := readSignature(write(t, "changed.exe", data))
	t.Log(s)
	if s.State != SignatureNotValid || s.Source != sourceEmbedded {
		t.Fatalf("changed copy: %+v", s)
	}
}
