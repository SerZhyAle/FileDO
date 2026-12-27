//go:build windows

package netdiag

import (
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
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// tlsServerWithDER serves h with a self-signed certificate valid until notAfter
// and also returns the leaf certificate's DER bytes.
func tlsServerWithDER(t *testing.T, notAfter time.Time, h http.HandlerFunc) (*httptest.Server, *x509.CertPool, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "filedo-test"},
		NotBefore:             time.Now().Add(-480 * time.Hour),
		NotAfter:              notAfter,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return srv, pool, der
}

// tlsServer serves h with a self-signed certificate valid until notAfter.
func tlsServer(t *testing.T, notAfter time.Time, h http.HandlerFunc) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	srv, pool, _ := tlsServerWithDER(t, notAfter, h)
	return srv, pool
}

func TestCheckURL_RedirectChainAndNoFollow(t *testing.T) {
	const wantModified = "Wed, 25 Dec 2024 04:00:00 GMT"
	const wantETag = `"cat-v1"`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" {
			http.Redirect(w, r, "/b", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Last-Modified", wantModified)
		w.Header().Set("ETag", wantETag)
	}))
	defer srv.Close()

	res, err := CheckURL(context.Background(), srv.URL+"/a", WebCheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Healthy || res.Method != "HEAD" || res.FinalURL != srv.URL+"/b" || res.ContentType != "text/plain" || res.LastModified != wantModified || res.ETag != wantETag {
		t.Fatalf("unexpected result %+v", res)
	}
	if len(res.Redirects) != 1 || res.Redirects[0].StatusCode != 302 {
		t.Fatalf("redirects %+v", res.Redirects)
	}

	res, err = CheckURL(context.Background(), srv.URL+"/a", WebCheckOptions{NoFollow: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 302 || res.Healthy || res.FinalURL != srv.URL+"/a" || len(res.Redirects) != 1 || res.LastModified != "" || res.ETag != "" {
		t.Fatalf("no-follow result %+v", res)
	}
}

func TestCheckURL_RedirectLimitAndRefusedURLs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	defer srv.Close()
	if _, err := CheckURL(context.Background(), srv.URL, WebCheckOptions{MaxRedirects: 2}); err == nil || !strings.Contains(err.Error(), "2 redirects") {
		t.Fatalf("want redirect limit, got %v", err)
	}
	for _, bad := range []string{"", "file:///c:/x", "ftp://h/x", "http://user:pw@127.0.0.1/"} {
		if _, err := CheckURL(context.Background(), bad, WebCheckOptions{}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestCheckURL_HeadFallsBackToOneGet(t *testing.T) {
	const wantModified = "Thu, 26 Dec 2024 05:00:00 GMT"
	const wantETag = `W/"fb-1"`
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Last-Modified", wantModified)
		w.Header().Set("ETag", wantETag)
		gets.Add(1)
	}))
	defer srv.Close()

	res, err := CheckURL(context.Background(), srv.URL, WebCheckOptions{})
	if err != nil || res.Method != "GET" || res.StatusCode != 200 || gets.Load() != 1 || res.LastModified != wantModified || res.ETag != wantETag {
		t.Fatalf("res %+v err %v gets %d", res, err, gets.Load())
	}
	res, err = CheckURL(context.Background(), srv.URL, WebCheckOptions{Method: "HEAD"})
	if err != nil || res.StatusCode != 405 || gets.Load() != 1 || res.LastModified != "" || res.ETag != "" {
		t.Fatalf("pinned HEAD: res %+v err %v", res, err)
	}
}

func TestCheckURL_ValidAndExpiredCertificate(t *testing.T) {
	var requests atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }

	good, pool := tlsServer(t, time.Now().Add(72*time.Hour), handler)
	res, err := CheckURL(context.Background(), good.URL, WebCheckOptions{rootCAs: pool})
	if err != nil || res.TLS == nil || !res.TLS.Valid || res.TLS.Expired || res.TLS.DaysRemaining < 2 {
		t.Fatalf("valid: res %+v tls %+v err %v", res, res.TLS, err)
	}

	requests.Store(0)
	notAfter := time.Now().Add(-240 * time.Hour)
	bad, pool := tlsServer(t, notAfter, handler)
	res, err = CheckURL(context.Background(), bad.URL, WebCheckOptions{rootCAs: pool})
	if err == nil || res.TLS == nil {
		t.Fatalf("expired: res %+v err %v", res, err)
	}
	want := "certificate expired on " + notAfter.UTC().Format("2006-01-02")
	if res.TLS.Valid || !res.TLS.Expired || res.TLS.VerifyError != want {
		t.Fatalf("expired tls %+v, want %q", res.TLS, want)
	}
	if requests.Load() != 0 {
		t.Fatalf("%d HTTP requests reached a server with an expired certificate", requests.Load())
	}
}

func TestProbeHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	res, err := ProbeHTTP(context.Background(), srv.URL, HTTPWaitProbeOptions{})
	if err != nil || res.Matched || res.StatusCode != 503 {
		t.Fatalf("res %+v err %v", res, err)
	}
	res, err = ProbeHTTP(context.Background(), srv.URL, HTTPWaitProbeOptions{ExpectedStatus: []int{503}})
	if err != nil || !res.Matched {
		t.Fatalf("expected status: res %+v err %v", res, err)
	}
	srv.Close()
	res, err = ProbeHTTP(context.Background(), srv.URL, HTTPWaitProbeOptions{Timeout: time.Second})
	if err == nil || res.Matched || res.Error == "" {
		t.Fatalf("closed server: res %+v err %v", res, err)
	}
}

func TestParseCertFingerprint(t *testing.T) {
	want := sha256.Sum256([]byte("filedo-cert-pin-vector"))
	hexLower := hex.EncodeToString(want[:])
	hexUpper := strings.ToUpper(hexLower)
	pairs := make([]string, 32)
	for i := range pairs {
		pairs[i] = hexLower[i*2 : i*2+2]
	}
	colonHex := strings.Join(pairs, ":")
	b64Raw := base64.RawStdEncoding.EncodeToString(want[:])
	b64Pad := base64.StdEncoding.EncodeToString(want[:])
	b64URL := base64.RawURLEncoding.EncodeToString(want[:])

	for _, in := range []string{
		"SHA256:" + b64Raw,
		"sha256:" + b64Raw,
		"SHA256:" + b64Pad,
		"SHA256:" + b64URL,
		"SHA256:" + hexLower,
		"SHA256:" + colonHex,
		hexLower,
		hexUpper,
		colonHex,
		"  SHA256:" + b64Raw + "  ",
	} {
		got, err := ParseCertFingerprint(in)
		if err != nil {
			t.Errorf("ParseCertFingerprint(%q) unexpected error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("ParseCertFingerprint(%q) = %x, want %x", in, got, want)
		}
	}

	for _, bad := range []string{
		"",
		"   ",
		"SHA256:",
		"SHA256:not-base64!!!",
		"SHA256:" + base64.RawStdEncoding.EncodeToString([]byte("short")),
		"SHA1:" + hexLower[:40],
		"MD5:" + hexLower[:32],
		hexLower[:62],
		"zz" + hexLower[2:],
		strings.Join(pairs[:31], ":"),
		"aa:b:" + strings.Join(pairs[2:], ":"),
	} {
		if _, err := ParseCertFingerprint(bad); err == nil {
			t.Errorf("ParseCertFingerprint(%q) succeeded, want error", bad)
		}
	}
}

func TestCheckURL_FingerprintReportedAndPinned(t *testing.T) {
	var requests atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }

	srv, pool, der := tlsServerWithDER(t, time.Now().Add(72*time.Hour), handler)
	sum := sha256.Sum256(der)
	wantHex := hex.EncodeToString(sum[:])
	wantPin := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	pairs := make([]string, 32)
	for i := range pairs {
		pairs[i] = wantHex[i*2 : i*2+2]
	}
	wantColon := strings.Join(pairs, ":")

	// Valid CA-trusted certificate reports both fingerprint forms with no pin match flag.
	res, err := CheckURL(context.Background(), srv.URL, WebCheckOptions{rootCAs: pool})
	if err != nil || res.TLS == nil || !res.TLS.Valid {
		t.Fatalf("trusted: res=%+v tls=%+v err=%v", res, res.TLS, err)
	}
	if res.TLS.Fingerprint != wantHex || res.TLS.FingerprintPin != wantPin || res.TLS.FingerprintMatched != nil {
		t.Fatalf("trusted fingerprint: %+v, want hex=%s pin=%s matched=nil", res.TLS, wantHex, wantPin)
	}

	// Untrusted self-signed certificate without pin still reports both fingerprint forms.
	res, err = CheckURL(context.Background(), srv.URL, WebCheckOptions{})
	if err == nil || res.TLS == nil || res.TLS.Valid {
		t.Fatalf("untrusted: res=%+v tls=%+v err=%v", res, res.TLS, err)
	}
	if res.TLS.Fingerprint != wantHex || res.TLS.FingerprintPin != wantPin || res.TLS.FingerprintMatched != nil {
		t.Fatalf("untrusted fingerprint: %+v, want hex=%s pin=%s matched=nil", res.TLS, wantHex, wantPin)
	}

	// Matching pins (base64, plain hex, colon-separated hex) pass without trusting CA.
	for _, pin := range []string{wantPin, wantHex, wantColon} {
		requests.Store(0)
		res, err = CheckURL(context.Background(), srv.URL, WebCheckOptions{ExpectedFingerprint: pin})
		if err != nil || res.TLS == nil || !res.TLS.Valid || res.TLS.FingerprintMatched == nil || !*res.TLS.FingerprintMatched {
			t.Fatalf("pin %q: res=%+v tls=%+v err=%v", pin, res, res.TLS, err)
		}
		if res.TLS.Fingerprint != wantHex || res.TLS.FingerprintPin != wantPin || requests.Load() != 1 {
			t.Fatalf("pin %q details: tls=%+v requests=%d", pin, res.TLS, requests.Load())
		}
	}

	// Wrong pin aborts before sending HTTP requests.
	other := sha256.Sum256([]byte("different-cert"))
	otherHex := hex.EncodeToString(other[:])
	requests.Store(0)
	res, err = CheckURL(context.Background(), srv.URL, WebCheckOptions{ExpectedFingerprint: otherHex})
	if !errors.Is(err, ErrFingerprintMismatch) || res.TLS == nil || res.TLS.Valid {
		t.Fatalf("mismatch: res=%+v tls=%+v err=%v", res, res.TLS, err)
	}
	if res.TLS.FingerprintMatched == nil || *res.TLS.FingerprintMatched || res.TLS.ExpectedFingerprint != otherHex || res.TLS.Fingerprint != wantHex {
		t.Fatalf("mismatch details: %+v", res.TLS)
	}
	if requests.Load() != 0 {
		t.Fatalf("%d HTTP requests reached server after fingerprint mismatch", requests.Load())
	}

	// Expired self-signed certificate with matching pin still fails as expired before HTTP bytes.
	expSrv, _, expDER := tlsServerWithDER(t, time.Now().Add(-48*time.Hour), handler)
	expSum := sha256.Sum256(expDER)
	expPin := "SHA256:" + base64.RawStdEncoding.EncodeToString(expSum[:])
	requests.Store(0)
	res, err = CheckURL(context.Background(), expSrv.URL, WebCheckOptions{ExpectedFingerprint: expPin})
	if err == nil || res.TLS == nil || res.TLS.Valid || !res.TLS.Expired || res.TLS.FingerprintMatched == nil || !*res.TLS.FingerprintMatched {
		t.Fatalf("expired pinned: res=%+v tls=%+v err=%v", res, res.TLS, err)
	}
	if requests.Load() != 0 {
		t.Fatalf("%d HTTP requests reached expired pinned server", requests.Load())
	}

	// Plain HTTP with a pin fails with ErrNoTLSForFingerprint.
	plain := httptest.NewServer(http.HandlerFunc(handler))
	defer plain.Close()
	res, err = CheckURL(context.Background(), plain.URL, WebCheckOptions{ExpectedFingerprint: wantPin})
	if !errors.Is(err, ErrNoTLSForFingerprint) || res.TLS != nil {
		t.Fatalf("plain HTTP with pin: res=%+v err=%v", res, err)
	}
}
