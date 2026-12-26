//go:build windows

package netdiag

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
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

// tlsServer serves h with a self-signed certificate valid until notAfter.
func tlsServer(t *testing.T, notAfter time.Time, h http.HandlerFunc) (*httptest.Server, *x509.CertPool) {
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
