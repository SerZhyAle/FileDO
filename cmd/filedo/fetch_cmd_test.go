//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/netdiag"
)

func runFetchJSONForTest(t *testing.T, args ...string) (machineAnswer, int) {
	t.Helper()
	resetRunOutcome()
	oldJSON, oldOut, oldIH := jsonOutputMode, jsonAnswerOut, globalInterruptHandler
	var buf bytes.Buffer
	jsonOutputMode = true
	jsonAnswerOut = &buf
	globalInterruptHandler = newInterruptHandlerNoSignals()
	defer func() {
		jsonOutputMode, jsonAnswerOut, globalInterruptHandler = oldJSON, oldOut, oldIH
		resetRunOutcome()
	}()

	line := append(append([]string{"fetch"}, args...), "nohist")
	hl := NewHistoryLogger(append([]string{"filedo"}, line...))
	hl.SetCommand("fetch", "", "")
	_ = dispatchLine(line, hl, false)
	finishRun()

	var ans machineAnswer
	raw := strings.TrimSpace(buf.String())
	if err := json.Unmarshal([]byte(raw), &ans); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	return ans, globalExitCode
}

const fetchTestBody = "0123456789abcdefghijklmnopqrstuvwxyz"

func fetchTestSum() string {
	sum := sha256.Sum256([]byte(fetchTestBody))
	return hex.EncodeToString(sum[:])
}

func fetchTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "f.bin", time.Time{}, strings.NewReader(fetchTestBody))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchGetVerifiedExistingAndReplace(t *testing.T) {
	srv := fetchTestServer(t)
	dst := filepath.Join(t.TempDir(), "f.bin")

	ans, code := runFetchJSONForTest(t, "get", srv.URL, dst, "--sha256", fetchTestSum())
	if code != 0 || ans.Data["verified"] != true || ans.Data["destination"] != dst || ans.Data["algo"] != "sha256" {
		t.Fatalf("verified download: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != fetchTestBody {
		t.Fatalf("content = %q, %v", got, err)
	}

	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ans, code := runFetchJSONForTest(t, "get", srv.URL, dst); code != 14 {
		t.Fatalf("existing destination: code=%d message=%q", code, ans.Message)
	}
	if got, _ := os.ReadFile(dst); string(got) != "old" {
		t.Fatalf("existing destination was changed: %q", got)
	}
	if ans, code := runFetchJSONForTest(t, "get", srv.URL, dst, "--replace"); code != 0 {
		t.Fatalf("--replace: code=%d message=%q", code, ans.Message)
	}
	if got, _ := os.ReadFile(dst); string(got) != fetchTestBody {
		t.Fatalf("--replace content = %q", got)
	}
}

func TestFetchGetMismatchAndRefusals(t *testing.T) {
	srv := fetchTestServer(t)
	dir := t.TempDir()
	dst := filepath.Join(dir, "f.bin")

	ans, code := runFetchJSONForTest(t, "get", srv.URL, dst, "--crc32", "00000000")
	if code != 1 || ans.Data["verified"] != false {
		t.Fatalf("mismatch: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("mismatch left %v", left)
	}

	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"get", srv.URL, dir, "--replace"}, 10},
		{[]string{"get", srv.URL, `\\.\PhysicalDrive0`}, 10},
		{[]string{"get", "ftp://host/f", dst}, 10},
		{[]string{"get", srv.URL, dst, "--expect", "abc"}, 10},
		{[]string{"get", srv.URL, dst, "--md5", strings.Repeat("0", 32), "--crc32", "00000000"}, 10},
		{[]string{"get", srv.URL, dst, "--reset"}, 10},
		{[]string{"get", srv.URL, dst, "--dry-run"}, 10},
		{[]string{"get", srv.URL, dst, "--atomic"}, 10},
		{[]string{"get", srv.URL, dst, "--max-bytes", "4"}, 10},
		{[]string{"check", srv.URL, "--max-bytes", "4"}, 10},
		{[]string{"check", srv.URL, "--resume"}, 10},
		{[]string{"send", srv.URL}, 10},
	} {
		if ans, code := runFetchJSONForTest(t, c.args...); code != c.code {
			t.Errorf("%v: code=%d, want %d (%q)", c.args, code, c.code, ans.Message)
		}
	}

	gone := httptest.NewServer(http.NotFoundHandler())
	defer gone.Close()
	if ans, code := runFetchJSONForTest(t, "get", gone.URL, dst); code != 15 {
		t.Fatalf("HTTP 404: code=%d message=%q", code, ans.Message)
	}
}

func TestFetchGetResume(t *testing.T) {
	cut := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cut {
			cut = false
			w.Header().Set("Content-Length", "36")
			_, _ = io.WriteString(w, fetchTestBody[:10])
			return
		}
		http.ServeContent(w, r, "f.bin", time.Time{}, strings.NewReader(fetchTestBody))
	}))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "f.bin")

	if ans, code := runFetchJSONForTest(t, "get", srv.URL, dst); code != 15 {
		t.Fatalf("interrupted: code=%d message=%q", code, ans.Message)
	}
	ans, code := runFetchJSONForTest(t, "get", srv.URL, dst, "--resume", "--sha256", fetchTestSum())
	if code != 0 || ans.Data["resumed"] != true || ans.Data["resumedFrom"] != float64(10) {
		t.Fatalf("resume: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}
}

// fetchCertServer serves HTTPS with a self-signed certificate ending at notAfter.
func fetchCertServer(t *testing.T, notAfter time.Time) *httptest.Server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    notAfter.Add(-48 * time.Hour),
		NotAfter:     notAfter,
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchCheckCertificateVerdicts(t *testing.T) {
	ended := time.Now().Add(-24 * time.Hour)
	ans, code := runFetchJSONForTest(t, "check", fetchCertServer(t, ended).URL)
	want := "Certificate expired on " + ended.UTC().Format("2006-01-02")
	if code != 1 || !strings.Contains(ans.Message, want) {
		t.Fatalf("expired: code=%d message=%q, want %q", code, ans.Message, want)
	}
	tlsData, _ := ans.Data["tls"].(map[string]any)
	if tlsData["expired"] != true || tlsData["valid"] != false {
		t.Fatalf("expired tls data = %v", tlsData)
	}

	untrusted := fetchCertServer(t, time.Now().Add(24*time.Hour))
	if ans, code := runFetchJSONForTest(t, "check", untrusted.URL); code != 1 {
		t.Fatalf("untrusted: code=%d message=%q", code, ans.Message)
	}
}

func TestFetchCheckValidAnswerAndNetworkError(t *testing.T) {
	old := fetchCheckURL
	defer func() { fetchCheckURL = old }()
	fetchCheckURL = func(_ context.Context, raw string, o netdiag.WebCheckOptions) (netdiag.WebCheckResult, error) {
		if o.Method != "GET" || !o.NoFollow || o.MaxRedirects != 3 || o.Timeout != 2*time.Second {
			t.Errorf("options = %+v", o)
		}
		return netdiag.WebCheckResult{URL: raw, FinalURL: raw, StatusCode: 200, ContentLength: 5,
			LastModified: "Wed, 25 Dec 2024 04:00:00 GMT", ETag: `"v1"`,
			TLS: &netdiag.TLSInfo{Valid: true, NotAfter: "2030-01-01T00:00:00Z"}}, nil
	}
	ans, code := runFetchJSONForTest(t, "check", "https://example.test/", "--method", "get", "--no-follow", "--max-redirects", "3", "--timeout", "2s")
	if code != 0 {
		t.Fatalf("valid HTTPS: code=%d message=%q", code, ans.Message)
	}
	for _, k := range []string{"url", "finalUrl", "statusCode", "contentLength", "lastModified", "etag", "elapsedMs", "tls"} {
		if _, ok := ans.Data[k]; !ok {
			t.Errorf("data lacks %q: %v", k, ans.Data)
		}
	}
	if ans.Data["lastModified"] != "Wed, 25 Dec 2024 04:00:00 GMT" || ans.Data["etag"] != `"v1"` {
		t.Fatalf("headers mismatch: %v", ans.Data)
	}

	fetchCheckURL = old
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	ln.Close()
	if ans, code := runFetchJSONForTest(t, "check", "http://"+closed, "--timeout", "3s"); code != 15 {
		t.Fatalf("closed port: code=%d message=%q", code, ans.Message)
	}
}

func TestFetchGetCustomHeadersAndRedaction(t *testing.T) {
	var gotUA, gotAuth string
	var gotAccept []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotAuth = r.Header.Get("Authorization")
		gotAccept = append([]string(nil), r.Header.Values("Accept")...)
		http.ServeContent(w, r, "release.json", time.Time{}, strings.NewReader(fetchTestBody))
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "release.json")
	secret := "ghp_superSecretTokenValue98765"
	ans, code := runFetchJSONForTest(
		t, "get", srv.URL, dst,
		"--header", "User-Agent: FileDO-Test/1.0",
		"--header", "Accept: application/vnd.github+json",
		"--header=Accept: application/octet-stream",
		"--header", "Authorization: Bearer "+secret,
	)
	if code != 0 {
		t.Fatalf("fetch get with headers: code=%d message=%q", code, ans.Message)
	}
	if gotUA != "FileDO-Test/1.0" || gotAuth != "Bearer "+secret || len(gotAccept) != 2 || gotAccept[0] != "application/vnd.github+json" || gotAccept[1] != "application/octet-stream" {
		t.Fatalf("received headers: ua=%q auth=%q accept=%v", gotUA, gotAuth, gotAccept)
	}
	rawAns, _ := json.Marshal(ans)
	if strings.Contains(string(rawAns), secret) {
		t.Fatalf("JSON answer leaked header secret: %s", rawAns)
	}

	// Malformed header lines return exit 10 and never echo the secret value.
	badSecret := "superSecretMalformedHeader"
	for _, bad := range []string{badSecret, ": emptyname", "Bad Name: " + badSecret, "X-Ok: a\r\n" + badSecret} {
		ans, code := runFetchJSONForTest(t, "get", srv.URL, filepath.Join(t.TempDir(), "x.bin"), "--header", bad)
		if code != 10 {
			t.Errorf("bad header %q: code=%d, want 10", bad, code)
		}
		if strings.Contains(ans.Message, badSecret) {
			t.Errorf("bad header %q leaked secret in error message: %q", bad, ans.Message)
		}
	}

	// History logger and event stream redact sensitive headers via redactCredentialArgs.
	in := []string{"filedo", "fetch", "get", srv.URL, dst, "--header", "User-Agent: FileDO-Test/1.0", "--header", "Authorization: Bearer " + secret, "--header=X-Api-Key: ksecret", "--header", badSecret}
	hl := NewHistoryLogger(in)
	if strings.Contains(hl.entry.FullCommand, secret) || strings.Contains(hl.entry.FullCommand, "ksecret") || strings.Contains(hl.entry.FullCommand, badSecret) {
		t.Fatalf("history command leaked secret: %q", hl.entry.FullCommand)
	}
	if !strings.Contains(hl.entry.FullCommand, "User-Agent: FileDO-Test/1.0") || !strings.Contains(hl.entry.FullCommand, "Authorization: ***") || !strings.Contains(hl.entry.FullCommand, "--header=X-Api-Key: ***") {
		t.Fatalf("unexpected redacted history command: %q", hl.entry.FullCommand)
	}
}

func TestFetchCheckAndGetReportHeaders(t *testing.T) {
	const wantModified = "Wed, 25 Dec 2024 04:00:00 GMT"
	const wantETag = `"cat-v1"`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/with" {
			w.Header().Set("Last-Modified", wantModified)
			w.Header().Set("ETag", wantETag)
		}
		_, _ = w.Write([]byte(fetchTestBody))
	}))
	defer srv.Close()

	ans, code := runFetchJSONForTest(t, "check", srv.URL+"/with")
	if code != 0 || ans.Data["lastModified"] != wantModified || ans.Data["etag"] != wantETag {
		t.Fatalf("check with headers: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}
	ans, code = runFetchJSONForTest(t, "check", srv.URL+"/none")
	if code != 0 {
		t.Fatalf("check without headers: code=%d message=%q", code, ans.Message)
	}
	if _, ok := ans.Data["lastModified"]; ok {
		t.Errorf("check without headers unexpectedly had lastModified: %v", ans.Data)
	}
	if _, ok := ans.Data["etag"]; ok {
		t.Errorf("check without headers unexpectedly had etag: %v", ans.Data)
	}

	dir := t.TempDir()
	ans, code = runFetchJSONForTest(t, "get", srv.URL+"/with", filepath.Join(dir, "with.bin"))
	if code != 0 || ans.Data["lastModified"] != wantModified || ans.Data["etag"] != wantETag {
		t.Fatalf("get with headers: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}
	ans, code = runFetchJSONForTest(t, "get", srv.URL+"/with", filepath.Join(dir, "bad.bin"), "--crc32", "00000000")
	if code != 1 || ans.Data["lastModified"] != wantModified || ans.Data["etag"] != wantETag {
		t.Fatalf("get mismatch with headers: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}
	ans, code = runFetchJSONForTest(t, "get", srv.URL+"/none", filepath.Join(dir, "none.bin"))
	if code != 0 {
		t.Fatalf("get without headers: code=%d message=%q", code, ans.Message)
	}
	if _, ok := ans.Data["lastModified"]; ok {
		t.Errorf("get without headers unexpectedly had lastModified: %v", ans.Data)
	}
	if _, ok := ans.Data["etag"]; ok {
		t.Errorf("get without headers unexpectedly had etag: %v", ans.Data)
	}
}
