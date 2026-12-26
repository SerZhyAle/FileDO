//go:build windows

package main

import (
	"crypto/sha512"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SHA-384 and SHA-512 are taken wherever a checksum is taken (FILEDO-1367).
func TestSha384AndSha512(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("published checksum lists use SHA-512\n")
	file := filepath.Join(dir, "a.bin")
	if err := os.WriteFile(file, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(payload) }))
	defer srv.Close()
	s384, s512 := sha512.Sum384(payload), sha512.Sum512(payload)
	for algo, sum := range map[string]string{"sha384": hex.EncodeToString(s384[:]), "sha512": hex.EncodeToString(s512[:])} {
		for _, args := range [][]string{
			{file, "--algo", algo}, {file, "--" + algo}, {file, "--expect", algo + ":" + strings.ToUpper(sum)},
			{file, "--algo", algo[:3] + "-" + algo[3:], "--expect", sum},
		} {
			ans, raw, code := runJSONDispatch(t, append(append([]string{"hash"}, args...), "--json")...)
			if code != 0 || ans.Data["algorithm"] != algo || !strings.Contains(raw, sum) {
				t.Errorf("hash %v: code=%d %s", args, code, raw)
			}
		}
		if _, raw, code := runJSONDispatch(t, "hash", file, "--expect", algo+":"+strings.Repeat("0", len(sum)), "--json"); code != 1 {
			t.Errorf("%s wrong value: code=%d %s", algo, code, raw)
		}
		list := filepath.Join(t.TempDir(), "SUMS")
		if err := os.WriteFile(list, []byte(sum+"  a.bin\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, raw, code := runJSONDispatch(t, "hash", dir, "--check", list, "--json"); code != 0 {
			t.Errorf("%s list: code=%d %s", algo, code, raw)
		}
		for _, args := range [][]string{{"--expect", sum}, {"--" + algo, sum}, {"--algo", algo}} {
			ans, code := runFetchJSONForTest(t, append([]string{"get", srv.URL, filepath.Join(t.TempDir(), "d")}, args...)...)
			if code != 0 || ans.Data["algo"] != algo || ans.Data["checksum"] != sum {
				t.Errorf("fetch %v: code=%d %v", args, code, ans.Data)
			}
		}
	}
}
