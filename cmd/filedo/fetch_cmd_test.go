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
	"encoding/base64"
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
	"sync/atomic"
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
	if ans.Data["sha256"] != fetchTestSum() || ans.Data["algorithm"] != "sha256" || ans.Data["sizeBytes"] != float64(len(fetchTestBody)) {
		t.Fatalf("verified download sha256/algorithm/sizeBytes: data=%v", ans.Data)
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
	for _, k := range []string{"sha256", "algorithm", "sizeBytes"} {
		if _, ok := ans.Data[k]; ok {
			t.Fatalf("mismatch unexpectedly reported data.%s=%v", k, ans.Data[k])
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("mismatch left %v", left)
	}

	// Non-sha256 --algo still reports data.sha256, data.algorithm="sha256" and data.sizeBytes.
	altDst := filepath.Join(dir, "alt.bin")
	ans, code = runFetchJSONForTest(t, "get", srv.URL, altDst, "--algo", "md5")
	if code != 0 || ans.Data["algo"] != "md5" || ans.Data["sha256"] != fetchTestSum() || ans.Data["algorithm"] != "sha256" || ans.Data["sizeBytes"] != float64(len(fetchTestBody)) {
		t.Fatalf("non-sha256 get: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}

	// 0-byte download reports sizeBytes=0 and the empty SHA-256.
	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "empty.bin", time.Time{}, strings.NewReader(""))
	}))
	defer emptySrv.Close()
	emptySum := sha256.Sum256(nil)
	ans, code = runFetchJSONForTest(t, "get", emptySrv.URL, filepath.Join(dir, "empty.bin"))
	if code != 0 || ans.Data["sha256"] != hex.EncodeToString(emptySum[:]) || ans.Data["algorithm"] != "sha256" || ans.Data["sizeBytes"] != float64(0) {
		t.Fatalf("empty get: code=%d data=%v message=%q", code, ans.Data, ans.Message)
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

// fetchCertServerWithDER serves HTTPS with a self-signed certificate ending at notAfter
// and returns the leaf certificate DER bytes.
func fetchCertServerWithDER(t *testing.T, notAfter time.Time) (*httptest.Server, []byte) {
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
	return srv, der
}

// fetchCertServer serves HTTPS with a self-signed certificate ending at notAfter.
func fetchCertServer(t *testing.T, notAfter time.Time) *httptest.Server {
	t.Helper()
	srv, _ := fetchCertServerWithDER(t, notAfter)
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

func TestFetchCheckFingerprintPinningAndFormats(t *testing.T) {
	srv, der := fetchCertServerWithDER(t, time.Now().Add(24*time.Hour))
	sum := sha256.Sum256(der)
	wantHex := hex.EncodeToString(sum[:])
	wantPin := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	pairs := make([]string, 32)
	for i := range pairs {
		pairs[i] = wantHex[i*2 : i*2+2]
	}
	wantColon := strings.Join(pairs, ":")

	// Without --fingerprint, untrusted self-signed cert still reports both fingerprint fields and exits 1.
	ans, code := runFetchJSONForTest(t, "check", srv.URL)
	tlsData, _ := ans.Data["tls"].(map[string]any)
	if code != 1 || tlsData["fingerprint"] != wantHex || tlsData["fingerprintPin"] != wantPin {
		t.Fatalf("untrusted without pin: code=%d tls=%v message=%q", code, tlsData, ans.Message)
	}

	// Matching pin in all accepted spellings passes with exit 0 and verdict Passed.
	for _, pin := range []string{wantPin, wantHex, strings.ToUpper(wantHex), wantColon} {
		ans, code = runFetchJSONForTest(t, "check", srv.URL, "--fingerprint", pin)
		tlsData, _ = ans.Data["tls"].(map[string]any)
		if code != 0 || ans.Verdict != "Passed" || tlsData["valid"] != true || tlsData["fingerprintMatched"] != true || tlsData["fingerprint"] != wantHex || tlsData["fingerprintPin"] != wantPin {
			t.Fatalf("matching pin %q: code=%d verdict=%q tls=%v message=%q", pin, code, ans.Verdict, tlsData, ans.Message)
		}
	}

	// Wrong pin (base64 and hex) fails with exit 1 and reports mismatch.
	other := sha256.Sum256([]byte("wrong-server-cert"))
	otherHex := hex.EncodeToString(other[:])
	otherPin := "SHA256:" + base64.RawStdEncoding.EncodeToString(other[:])
	for _, pin := range []string{otherPin, otherHex} {
		ans, code = runFetchJSONForTest(t, "check", srv.URL, "--fingerprint", pin)
		tlsData, _ = ans.Data["tls"].(map[string]any)
		if code != 1 || tlsData["valid"] != false || tlsData["fingerprintMatched"] != false || tlsData["expectedFingerprint"] != otherHex {
			t.Fatalf("wrong pin %q: code=%d tls=%v message=%q", pin, code, tlsData, ans.Message)
		}
	}

	// Expired self-signed cert with matching pin still fails as expired.
	ended := time.Now().Add(-24 * time.Hour)
	expSrv, expDER := fetchCertServerWithDER(t, ended)
	expSum := sha256.Sum256(expDER)
	expPin := "SHA256:" + base64.RawStdEncoding.EncodeToString(expSum[:])
	wantExp := "Certificate expired on " + ended.UTC().Format("2006-01-02")
	ans, code = runFetchJSONForTest(t, "check", expSrv.URL, "--fingerprint", expPin)
	tlsData, _ = ans.Data["tls"].(map[string]any)
	if code != 1 || !strings.Contains(ans.Message, wantExp) || tlsData["expired"] != true || tlsData["fingerprintMatched"] != true {
		t.Fatalf("expired pinned: code=%d tls=%v message=%q, want %q", code, tlsData, ans.Message, wantExp)
	}

	// Plain HTTP with a valid fingerprint exits 1.
	plain := fetchTestServer(t)
	ans, code = runFetchJSONForTest(t, "check", plain.URL, "--fingerprint", wantPin)
	if code != 1 {
		t.Fatalf("plain HTTP with pin: code=%d message=%q, want 1", code, ans.Message)
	}

	// Malformed, duplicate, and fetch get --fingerprint return exit 10.
	dst := filepath.Join(t.TempDir(), "x.bin")
	for _, args := range [][]string{
		{"check", srv.URL, "--fingerprint", "not-a-pin"},
		{"check", srv.URL, "--fingerprint", wantPin, "--fingerprint", wantHex},
		{"get", srv.URL, dst, "--fingerprint", wantPin},
	} {
		if ans, code = runFetchJSONForTest(t, args...); code != 10 {
			t.Errorf("%v: code=%d, want 10 (%q)", args, code, ans.Message)
		}
	}
}

func TestFetchCheckMultiURLAndItemsFrom(t *testing.T) {
	old := fetchCheckURL
	defer func() { fetchCheckURL = old }()

	// Bounded concurrency + ordered results + all-ok exit 0.
	var cur, peak atomic.Int32
	fetchCheckURL = func(_ context.Context, raw string, o netdiag.WebCheckOptions) (netdiag.WebCheckResult, error) {
		n := cur.Add(1)
		for {
			prev := peak.Load()
			if n <= prev || peak.CompareAndSwap(prev, n) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		cur.Add(-1)
		return netdiag.WebCheckResult{
			URL:           raw,
			FinalURL:      raw,
			StatusCode:    200,
			Status:        "200 OK",
			ContentLength: 10,
			ElapsedMs:     15,
			Healthy:       true,
		}, nil
	}
	urls := []string{"https://a.test/1", "https://b.test/2", "https://c.test/3", "https://d.test/4"}
	ans, code := runFetchJSONForTest(t, append([]string{"check", "--concurrency", "2"}, urls...)...)
	if code != 0 || ans.Data["allOk"] != true || ans.Data["urlCount"] != float64(4) || ans.Data["okCount"] != float64(4) || ans.Data["failedCount"] != float64(0) || ans.Data["concurrency"] != float64(2) {
		t.Fatalf("multi-URL ok: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}
	if peak.Load() > 2 {
		t.Fatalf("concurrency exceeded bound 2: peak=%d", peak.Load())
	}
	gotURLs, ok := ans.Data["urls"].([]any)
	if !ok || len(gotURLs) != len(urls) {
		t.Fatalf("urls=%#v, want %d items", ans.Data["urls"], len(urls))
	}
	for i, want := range urls {
		row := gotURLs[i].(map[string]any)
		if row["url"] != want || row["status"] != "ok" || row["httpStatus"] != float64(200) {
			t.Errorf("row[%d]=%v, want url=%s ok 200", i, row, want)
		}
	}

	// Single positional URL keeps the original flat JSON shape (no data.urls).
	ans, code = runFetchJSONForTest(t, "check", "https://single.test/")
	if code != 0 || ans.Data["url"] != "https://single.test/" || ans.Data["statusCode"] != float64(200) {
		t.Fatalf("single URL shape: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}
	if _, hasURLs := ans.Data["urls"]; hasURLs {
		t.Fatalf("single positional URL unexpectedly included data.urls: %v", ans.Data)
	}

	// Partial failure: OK + TLS error + network error -> all finish, exit 15.
	fetchCheckURL = func(_ context.Context, raw string, o netdiag.WebCheckOptions) (netdiag.WebCheckResult, error) {
		switch raw {
		case "https://ok.test/":
			return netdiag.WebCheckResult{URL: raw, FinalURL: raw, StatusCode: 200, Status: "200 OK", ContentLength: 1}, nil
		case "https://tls.test/":
			return netdiag.WebCheckResult{URL: raw, FinalURL: raw, TLS: &netdiag.TLSInfo{Valid: false, Expired: true, ExpiredOn: "2020-01-01"}}, io.EOF
		default:
			return netdiag.WebCheckResult{URL: raw}, context.DeadlineExceeded
		}
	}
	ans, code = runFetchJSONForTest(t, "check", "https://ok.test/", "https://tls.test/", "https://net.test/")
	if code != 15 || ans.Data["okCount"] != float64(1) || ans.Data["failedCount"] != float64(2) || ans.Data["tlsFailedCount"] != float64(1) || ans.Data["allOk"] != false {
		t.Fatalf("mixed partial failure: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}
	rows := ans.Data["urls"].([]any)
	if r0 := rows[0].(map[string]any); r0["status"] != "ok" || r0["httpStatus"] != float64(200) {
		t.Errorf("row[0]=%v", r0)
	}
	if r1 := rows[1].(map[string]any); r1["status"] != "tls-error" || r1["tls"] == nil || r1["error"] == "" {
		t.Errorf("row[1]=%v", r1)
	}
	if r2 := rows[2].(map[string]any); r2["status"] != "error" || r2["httpStatus"] != float64(0) || r2["error"] == "" {
		t.Errorf("row[2]=%v", r2)
	}

	// TLS-only failure exits 1.
	ans, code = runFetchJSONForTest(t, "check", "https://ok.test/", "https://tls.test/")
	if code != 1 || ans.Data["okCount"] != float64(1) || ans.Data["tlsFailedCount"] != float64(1) {
		t.Fatalf("tls-only failure: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}

	// --items-from <file> (with BOM, CRLF, blanks, quotes) and --items-from - (stdin).
	fetchCheckURL = func(_ context.Context, raw string, o netdiag.WebCheckOptions) (netdiag.WebCheckResult, error) {
		return netdiag.WebCheckResult{URL: raw, FinalURL: raw, StatusCode: 204, Status: "204 No Content"}, nil
	}
	listFile := filepath.Join(t.TempDir(), "urls.txt")
	if err := os.WriteFile(listFile, []byte("\xEF\xBB\xBFhttps://one.test/\r\n\r\n\"https://two.test/\"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, code = runFetchJSONForTest(t, "check", "--items-from", listFile)
	if code != 0 || ans.Data["urlCount"] != float64(2) || ans.Data["okCount"] != float64(2) {
		t.Fatalf("--items-from file: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}

	oldStdin, oldTTY := itemsStdin, itemsStdinIsTerminal
	defer func() { itemsStdin, itemsStdinIsTerminal = oldStdin, oldTTY }()
	itemsStdinIsTerminal = func() bool { return false }
	itemsStdin = strings.NewReader("https://stdin.test/\n")
	ans, code = runFetchJSONForTest(t, "check", "--items-from", "-")
	if code != 0 || ans.Data["urlCount"] != float64(1) {
		t.Fatalf("--items-from -: code=%d data=%v message=%q", code, ans.Data, ans.Message)
	}
	if _, hasURLs := ans.Data["urls"]; !hasURLs {
		t.Fatalf("--items-from with 1 URL must return data.urls: %v", ans.Data)
	}

	// Validation & refusals (exit 10/11).
	badList := filepath.Join(t.TempDir(), "bad.txt")
	_ = os.WriteFile(badList, []byte("https://ok.test/\nftp://bad.test/\n"), 0o644)
	emptyList := filepath.Join(t.TempDir(), "empty.txt")
	_ = os.WriteFile(emptyList, []byte("   \n"), 0o644)
	dst := filepath.Join(t.TempDir(), "out.bin")
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"check"}, 10},
		{[]string{"check", "--items-from", listFile, "https://extra.test/"}, 10},
		{[]string{"check", "--items-from", listFile, "--items-from", listFile}, 10},
		{[]string{"check", "--items-from", filepath.Join(t.TempDir(), "missing.txt")}, 11},
		{[]string{"check", "--items-from", badList}, 10},
		{[]string{"check", "--items-from", emptyList}, 10},
		{[]string{"check", "https://ok.test/", "https://user:pw@secret.test/"}, 10},
		{[]string{"check", "https://ok.test/", "--concurrency", "0"}, 10},
		{[]string{"check", "https://ok.test/", "--concurrency", "33"}, 10},
		{[]string{"get", "https://ok.test/", dst, "--items-from", listFile}, 10},
		{[]string{"get", "https://ok.test/", dst, "--concurrency", "2"}, 10},
	} {
		if ans, code = runFetchJSONForTest(t, tc.args...); code != tc.code {
			t.Errorf("%v: code=%d, want %d (%q)", tc.args, code, tc.code, ans.Message)
		}
	}
}
