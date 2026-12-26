//go:build windows

package netdiag

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	// DefaultWebTimeout bounds one whole CheckURL or ProbeHTTP call.
	DefaultWebTimeout = 15 * time.Second
	// DefaultMaxRedirects is the redirect hop limit when none is given.
	DefaultMaxRedirects = 10
)

// RedirectHop is one redirect answer.
type RedirectHop struct {
	StatusCode int    `json:"statusCode"`
	URL        string `json:"url"`
	Location   string `json:"location"`
}

// TLSInfo describes the server certificate. Valid is true only when the strict
// handshake succeeded.
type TLSInfo struct {
	Version       string   `json:"version,omitempty"`
	Subject       string   `json:"subject,omitempty"`
	Issuer        string   `json:"issuer,omitempty"`
	DNSNames      []string `json:"dnsNames,omitempty"`
	NotBefore     string   `json:"notBefore,omitempty"` // RFC3339
	NotAfter      string   `json:"notAfter,omitempty"`  // RFC3339
	DaysRemaining int      `json:"daysRemaining"`
	Valid         bool     `json:"valid"`
	Expired       bool     `json:"expired"`
	ExpiredOn     string   `json:"expiredOn,omitempty"` // YYYY-MM-DD
	VerifyError   string   `json:"verifyError,omitempty"`
}

// WebCheckOptions configures CheckURL.
type WebCheckOptions struct {
	Method       string        // "", "HEAD" or "GET"; "" is HEAD with one GET fallback on 405/501
	Timeout      time.Duration // whole check (default DefaultWebTimeout)
	MaxRedirects int           // default DefaultMaxRedirects
	NoFollow     bool          // stop at the first redirect answer

	rootCAs *x509.CertPool // tests only; nil is the system store
}

// WebCheckResult is what an anonymous visitor got.
type WebCheckResult struct {
	URL           string        `json:"url"`
	FinalURL      string        `json:"finalUrl"`
	Method        string        `json:"method"`
	StatusCode    int           `json:"statusCode"`
	Status        string        `json:"status"`
	ContentType   string        `json:"contentType,omitempty"`
	ContentLength int64         `json:"contentLength"` // -1 when the server did not say
	LastModified  string        `json:"lastModified,omitempty"`
	ETag          string        `json:"etag,omitempty"`
	ElapsedMs     int64         `json:"elapsedMs"`
	Healthy       bool          `json:"healthy"` // 200..299
	Redirects     []RedirectHop `json:"redirects,omitempty"`
	TLS           *TLSInfo      `json:"tls,omitempty"`
}

// HTTPWaitProbeOptions configures ProbeHTTP.
type HTTPWaitProbeOptions struct {
	Method         string        // "", "HEAD" or "GET"
	ExpectedStatus []int         // empty means 200..299
	Timeout        time.Duration // per request (default DefaultWebTimeout)
	MaxRedirects   int
	NoFollow       bool

	rootCAs *x509.CertPool
}

// HTTPProbeResult is one readiness probe.
type HTTPProbeResult struct {
	URL        string `json:"url"`
	FinalURL   string `json:"finalUrl"`
	Method     string `json:"method"`
	StatusCode int    `json:"statusCode"`
	Matched    bool   `json:"matched"`
	ElapsedMs  int64  `json:"elapsedMs"`
	Error      string `json:"error,omitempty"`
}

// CheckURL asks a web address anonymously: no cookies, no browser, nothing
// written to disk. A certificate failure returns the error together with a
// result whose TLS part says what is wrong with the certificate.
func CheckURL(ctx context.Context, rawURL string, opts WebCheckOptions) (WebCheckResult, error) {
	res := WebCheckResult{URL: rawURL, FinalURL: rawURL, ContentLength: -1}
	u, err := parseWebURL(rawURL)
	if err != nil {
		return res, err
	}
	method, fallback, err := webMethod(opts.Method)
	if err != nil {
		return res, err
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultWebTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	visit := newVisitor(opts.rootCAs, opts.MaxRedirects, opts.NoFollow)
	res.Method = method
	resp, err := visit.do(ctx, method, u)
	if err == nil && fallback && (resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented) {
		resp.Body.Close()
		res.Method = http.MethodGet
		resp, err = visit.do(ctx, http.MethodGet, u)
	}
	res.Redirects = visit.hops
	if visit.last != nil {
		res.FinalURL = visit.last.String()
	}
	if err != nil {
		res.TLS = diagnoseTLS(ctx, visit.last, err)
		res.ElapsedMs = time.Since(start).Milliseconds()
		return res, err
	}
	resp.Body.Close()

	res.ElapsedMs = time.Since(start).Milliseconds()
	res.StatusCode = resp.StatusCode
	res.Status = resp.Status
	res.ContentType = resp.Header.Get("Content-Type")
	res.ContentLength = resp.ContentLength
	res.LastModified = resp.Header.Get("Last-Modified")
	res.ETag = resp.Header.Get("ETag")
	res.Healthy = resp.StatusCode >= 200 && resp.StatusCode <= 299
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		info := certInfo(resp.TLS.PeerCertificates[0])
		info.Version = tls.VersionName(resp.TLS.Version)
		info.Valid = true
		res.TLS = info
	}
	return res, nil
}

// ProbeHTTP is one readiness request for a waiting loop. An unexpected status
// is Matched=false without an error.
func ProbeHTTP(ctx context.Context, rawURL string, opts HTTPWaitProbeOptions) (HTTPProbeResult, error) {
	checked, err := CheckURL(ctx, rawURL, WebCheckOptions{
		Method:       opts.Method,
		Timeout:      opts.Timeout,
		MaxRedirects: opts.MaxRedirects,
		NoFollow:     opts.NoFollow,
		rootCAs:      opts.rootCAs,
	})
	res := HTTPProbeResult{
		URL:        rawURL,
		FinalURL:   checked.FinalURL,
		Method:     checked.Method,
		StatusCode: checked.StatusCode,
		ElapsedMs:  checked.ElapsedMs,
	}
	if err != nil {
		res.Error = err.Error()
		return res, err
	}
	if len(opts.ExpectedStatus) == 0 {
		res.Matched = checked.Healthy
	} else {
		res.Matched = slices.Contains(opts.ExpectedStatus, checked.StatusCode)
	}
	return res, nil
}

func parseWebURL(rawURL string) (*url.URL, error) {
	if strings.TrimSpace(rawURL) == "" {
		return nil, fmt.Errorf("URL must not be empty")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	if err := checkWebURL(u); err != nil {
		return nil, err
	}
	return u, nil
}

// checkWebURL holds for the given address and for every redirect target.
func checkWebURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported URL scheme %q (http or https only)", u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("URL has no host")
	}
	if u.User != nil {
		return fmt.Errorf("URL must not carry a user name or password")
	}
	return nil
}

func webMethod(m string) (method string, fallback bool, err error) {
	switch strings.ToUpper(m) {
	case "":
		return http.MethodHead, true, nil
	case http.MethodHead:
		return http.MethodHead, false, nil
	case http.MethodGet:
		return http.MethodGet, false, nil
	}
	return "", false, fmt.Errorf("unsupported method %q (HEAD or GET)", m)
}

func anonymousTransport(rootCAs *x509.CertPool) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	t.DisableCompression = true
	t.TLSClientConfig = &tls.Config{RootCAs: rootCAs}
	return t
}

// visitor is an anonymous client that remembers the redirect chain and the last
// address it asked.
type visitor struct {
	client *http.Client
	hops   []RedirectHop
	last   *url.URL
}

func newVisitor(rootCAs *x509.CertPool, maxRedirects int, noFollow bool) *visitor {
	if maxRedirects <= 0 {
		maxRedirects = DefaultMaxRedirects
	}
	v := &visitor{}
	v.client = &http.Client{
		Jar:       nil,
		Transport: anonymousTransport(rootCAs),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			hop := RedirectHop{URL: via[len(via)-1].URL.Redacted(), Location: req.URL.Redacted()}
			if req.Response != nil {
				hop.StatusCode = req.Response.StatusCode
			}
			v.hops = append(v.hops, hop)
			if noFollow {
				return http.ErrUseLastResponse
			}
			if len(via) > maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			if err := checkWebURL(req.URL); err != nil {
				return err
			}
			v.last = req.URL
			return nil
		},
	}
	return v
}

// do starts a fresh chain at u.
func (v *visitor) do(ctx context.Context, method string, u *url.URL) (*http.Response, error) {
	v.hops, v.last = nil, u
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, err
	}
	return v.client.Do(req)
}

func certInfo(leaf *x509.Certificate) *TLSInfo {
	now := time.Now()
	info := &TLSInfo{
		Subject:       leaf.Subject.String(),
		Issuer:        leaf.Issuer.String(),
		DNSNames:      leaf.DNSNames,
		NotBefore:     leaf.NotBefore.UTC().Format(time.RFC3339),
		NotAfter:      leaf.NotAfter.UTC().Format(time.RFC3339),
		DaysRemaining: int(math.Floor(leaf.NotAfter.Sub(now).Hours() / 24)),
	}
	if now.After(leaf.NotAfter) {
		info.Expired = true
		info.ExpiredOn = leaf.NotAfter.UTC().Format("2006-01-02")
	}
	return info
}

// diagnoseTLS explains a certificate failure. It makes one handshake that
// verifies nothing, sends no HTTP bytes and is closed at once, only to read the
// leaf certificate. The result is never Valid.
func diagnoseTLS(ctx context.Context, target *url.URL, cause error) *TLSInfo {
	var verifyErr *tls.CertificateVerificationError
	if target == nil || !errors.As(cause, &verifyErr) {
		return nil
	}
	certs, version := verifyErr.UnverifiedCertificates, ""

	// Through a proxy a direct dial could reach another server, so the
	// certificates of the failed handshake are all there is.
	proxy, err := http.ProxyFromEnvironment(&http.Request{URL: target})
	if err == nil && proxy == nil {
		port := target.Port()
		if port == "" {
			port = "443"
		}
		d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true, ServerName: target.Hostname()}}
		if conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(target.Hostname(), port)); err == nil {
			state := conn.(*tls.Conn).ConnectionState()
			conn.Close()
			certs, version = state.PeerCertificates, tls.VersionName(state.Version)
		}
	}

	info := &TLSInfo{}
	if len(certs) > 0 {
		info = certInfo(certs[0])
	}
	info.Version = version
	if info.Expired {
		info.VerifyError = "certificate expired on " + info.ExpiredOn
	} else {
		info.VerifyError = verifyErr.Err.Error()
	}
	return info
}
