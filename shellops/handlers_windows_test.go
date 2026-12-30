//go:build windows

package shellops

import (
	"errors"
	"fmt"
	"testing"
)

func saveHandlerSeam(t *testing.T) {
	t.Helper()
	orig := assocQueryStringFn
	t.Cleanup(func() {
		assocQueryStringFn = orig
	})
}

func TestQueryHandlerExtensionsAndProtocols(t *testing.T) {
	saveHandlerSeam(t)
	assocQueryStringFn = func(flags, assocStr uint32, assoc, verb string) (string, error) {
		isProto := (flags & assocFIsProtocol) != 0
		key := fmt.Sprintf("%v|%s|%s|%d", isProto, assoc, verb, assocStr)
		table := map[string]string{
			"false|.txt|open|4":       "Notepad",
			"false|.txt|open|2":       `C:\Windows\System32\notepad.exe`,
			"false|.txt|open|1":       `"C:\Windows\System32\notepad.exe" "%1"`,
			"false|.txt|open|20":      "txtfilelegacy",
			"false|.txt|print|1":      `"C:\Windows\System32\notepad.exe" /p "%1"`,
			"true|https|open|4":       "Browser",
			"true|https|open|2":       `C:\Browser\browser.exe`,
			"true|https|open|1":       `"C:\Browser\browser.exe" -- "%1"`,
			"true|https|open|20":      "ChromeHTML",
			"true|mailto|open|4":      "Mail App",
			"true|mailto|open|20":     "AppXmail",
			"true|customproto|open|4": "Custom Handler",
			"true|customproto|open|2": `C:\Tools\custom.exe`,
			"false|.pdf|edit|4":       "PDF Editor",
			"false|.pdf|edit|2":       `C:\Tools\pdfedit.exe`,
		}
		if v, ok := table[key]; ok {
			return v, nil
		}
		return "", errors.New("not found")
	}

	cases := []struct {
		name     string
		req      HandlerRequest
		wantKey  string
		wantKind string
		wantVerb string
		wantApp  string
		wantProg string
	}{
		{"dotted ext", HandlerRequest{Target: ".TXT"}, ".txt", HandlerKindExtension, "open", "Notepad", "txtfilelegacy"},
		{"bare ext", HandlerRequest{Target: "txt"}, ".txt", HandlerKindExtension, "open", "Notepad", "txtfilelegacy"},
		{"file path", HandlerRequest{Target: `C:\tmp\readme.txt`}, ".txt", HandlerKindExtension, "open", "Notepad", "txtfilelegacy"},
		{"custom verb print", HandlerRequest{Target: ".txt", Verb: "print"}, ".txt", HandlerKindExtension, "print", "", ""},
		{"known protocol bare", HandlerRequest{Target: "https"}, "https", HandlerKindProtocol, "open", "Browser", "ChromeHTML"},
		{"known protocol colon", HandlerRequest{Target: "https:"}, "https", HandlerKindProtocol, "open", "Browser", "ChromeHTML"},
		{"mailto bare", HandlerRequest{Target: "mailto"}, "mailto", HandlerKindProtocol, "open", "Mail App", "AppXmail"},
		{"full URL", HandlerRequest{Target: "https://example.com/a"}, "https", HandlerKindProtocol, "open", "Browser", "ChromeHTML"},
		{"custom bare protocol fallback", HandlerRequest{Target: "customproto"}, "customproto", HandlerKindProtocol, "open", "Custom Handler", ""},
		{"custom verb edit", HandlerRequest{Target: "pdf", Verb: "edit"}, ".pdf", HandlerKindExtension, "edit", "PDF Editor", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := QueryHandler(tc.req)
			if err != nil {
				t.Fatalf("QueryHandler(%+v) failed: %v", tc.req, err)
			}
			if !res.ReadOnly {
				t.Fatalf("QueryHandler must report ReadOnly=true")
			}
			if res.QueryKey != tc.wantKey || res.QueryKind != tc.wantKind || res.Verb != tc.wantVerb {
				t.Fatalf("got (%q, %q, %q), want (%q, %q, %q)", res.QueryKey, res.QueryKind, res.Verb, tc.wantKey, tc.wantKind, tc.wantVerb)
			}
			if tc.wantApp != "" && res.FriendlyAppName != tc.wantApp {
				t.Fatalf("FriendlyAppName = %q, want %q", res.FriendlyAppName, tc.wantApp)
			}
			if tc.wantProg != "" && res.ProgID != tc.wantProg {
				t.Fatalf("ProgID = %q, want %q", res.ProgID, tc.wantProg)
			}
		})
	}
}

func TestQueryHandlerErrors(t *testing.T) {
	saveHandlerSeam(t)
	assocQueryStringFn = func(uint32, uint32, string, string) (string, error) {
		return "", errors.New("none")
	}

	cases := []struct {
		name string
		req  HandlerRequest
		want error
	}{
		{"empty", HandlerRequest{Target: ""}, ErrInvalidTarget},
		{"raw device", HandlerRequest{Target: `\\.\COM1`}, ErrRefused},
		{"bad ext", HandlerRequest{Target: "."}, ErrInvalidTarget},
		{"path without ext", HandlerRequest{Target: `C:\tmp\noext`}, ErrInvalidTarget},
		{"blocked scheme", HandlerRequest{Target: "javascript:alert(1)"}, ErrRefused},
		{"blocked colon scheme", HandlerRequest{Target: "javascript:"}, ErrRefused},
		{"bad verb", HandlerRequest{Target: ".txt", Verb: "open bad"}, ErrInvalidTarget},
		{"not found", HandlerRequest{Target: ".nope"}, ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := QueryHandler(tc.req)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got err %v, want %v", err, tc.want)
			}
		})
	}
}

func TestQueryHandlerLiveReadOnlyTxt(t *testing.T) {
	for _, target := range []string{".txt", "txt"} {
		res, err := QueryHandler(HandlerRequest{Target: target})
		if err != nil {
			t.Fatalf("live QueryHandler(%q) failed: %v", target, err)
		}
		if !res.ReadOnly || res.QueryKey != ".txt" || res.QueryKind != HandlerKindExtension {
			t.Fatalf("unexpected live .txt metadata: %+v", res)
		}
		if res.FriendlyAppName == "" && res.Executable == "" && res.Command == "" && res.ProgID == "" {
			t.Fatalf("live .txt query returned all empty fields: %+v", res)
		}
	}

	if _, err := QueryHandler(HandlerRequest{Target: ".zzznosuchfiledoext99999"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("live unknown extension: got %v, want ErrNotFound", err)
	}
}
