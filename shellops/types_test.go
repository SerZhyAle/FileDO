package shellops

import (
	"errors"
	"strings"
	"testing"
)

func TestSentinelsDistinct(t *testing.T) {
	sentinels := []error{
		ErrInvalidTarget,
		ErrNotFound,
		ErrRefused,
		ErrConfirmationRequired,
		ErrOversized,
		ErrSecretDetected,
	}
	for i := 0; i < len(sentinels); i++ {
		if sentinels[i] == nil {
			t.Fatalf("sentinel[%d] is nil", i)
		}
		for j := i + 1; j < len(sentinels); j++ {
			if errors.Is(sentinels[i], sentinels[j]) {
				t.Fatalf("sentinels[%d] and [%d] unexpectedly match: %v", i, j, sentinels[i])
			}
		}
	}
}

func TestIsRawDevicePath(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"", false},
		{`C:\Windows\System32`, false},
		{`\\server\share\file.txt`, false},
		{`\\?\C:\long\path\file.txt`, false},
		{`\\?\c:\lower`, false},
		{`\\?\C:`, false},
		{`//?/D:/file.txt`, false},
		{`\\.\PhysicalDrive0`, true},
		{`//./PhysicalDrive0`, true},
		{`\??\C:\foo`, true},
		{`/??/C:\foo`, true},
		{`\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\`, true},
		{`\\?\PhysicalDrive0`, true},
		{`\\?\GLOBALROOT\Device\HarddiskVolume1`, true},
		{`\\?\PIPE\something`, true},
		{`\\?\UNC\server\share`, true},
		{`\\?\`, true},
		{`\\?\C:foo`, true},
		{`  \\.\COM1  `, true},
	}
	for _, tc := range cases {
		if got := IsRawDevicePath(tc.raw); got != tc.want {
			t.Errorf("IsRawDevicePath(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestValidateVerb(t *testing.T) {
	if v, err := ValidateVerb(""); err != nil || v != "" {
		t.Fatalf("empty verb: got (%q, %v), want (\"\", nil)", v, err)
	}
	if v, err := ValidateVerb("  edit  "); err != nil || v != "edit" {
		t.Fatalf("trimmed verb: got (%q, %v), want (\"edit\", nil)", v, err)
	}
	bad := []string{
		"open now",
		"open\tnow",
		"open\x00",
		"open\n",
		"open\x7f",
		strings.Repeat("a", MaxVerbLen+1),
	}
	for _, b := range bad {
		if _, err := ValidateVerb(b); !errors.Is(err, ErrInvalidTarget) {
			t.Errorf("ValidateVerb(%q): got err %v, want ErrInvalidTarget", b, err)
		}
	}
}

func TestValidateURI(t *testing.T) {
	cases := []struct {
		raw        string
		wantScheme string
		wantIsURI  bool
		wantErr    error
	}{
		{`C:\temp\note.txt`, "", false, nil},
		{`c:/temp/note.txt`, "", false, nil},
		{`relative\file.txt`, "", false, nil},
		{`\\server\share\file.txt`, "", false, nil},
		{`https://example.com/path?q=1`, "https", true, nil},
		{`HTTP://EXAMPLE.COM`, "http", true, nil},
		{`mailto:user@example.com`, "mailto", true, nil},
		{`ms-settings:display`, "ms-settings", true, nil},
		{`file:///C:/temp/doc.txt`, "file", true, nil},
		{`javascript:alert(1)`, "javascript", true, ErrRefused},
		{`VBScript:msgbox(1)`, "vbscript", true, ErrRefused},
		{`data:text/html,hi`, "data", true, ErrRefused},
		{`https://`, "https", true, ErrInvalidTarget},
		{`http:///nohost`, "http", true, ErrInvalidTarget},
		{`file:////./PhysicalDrive0`, "file", true, ErrRefused},
		{`custom:`, "custom", true, ErrInvalidTarget},
		{`https://example.com/has space`, "", true, ErrInvalidTarget},
		{`https://example.com/bad` + "\x00", "", true, ErrInvalidTarget},
	}
	for _, tc := range cases {
		scheme, isURI, err := ValidateURI(tc.raw)
		if isURI != tc.wantIsURI {
			t.Errorf("ValidateURI(%q) isURI = %v, want %v", tc.raw, isURI, tc.wantIsURI)
		}
		if scheme != tc.wantScheme {
			t.Errorf("ValidateURI(%q) scheme = %q, want %q", tc.raw, scheme, tc.wantScheme)
		}
		if tc.wantErr != nil {
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("ValidateURI(%q) err = %v, want %v", tc.raw, err, tc.wantErr)
			}
		} else if err != nil {
			t.Errorf("ValidateURI(%q) unexpected err = %v", tc.raw, err)
		}
	}
}
