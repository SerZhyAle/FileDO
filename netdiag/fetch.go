//go:build windows

package netdiag

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

const (
	metaSuffix = ".meta"
	lockSuffix = ".lock"
	// fetchCheckpoint is how often the sidecar records flushed bytes.
	fetchCheckpoint = 8 << 20
	resumeOverlap   = 64 << 10 // bytes compared before a resume without ETag and Last-Modified
)

// ErrTooLarge is returned when a download exceeds FetchOptions.MaxBytes.
var ErrTooLarge = errors.New("download is larger than the allowed size")

// ChecksumMismatchError reports a finished download with the wrong content.
// Nothing is left on disk and the destination is not touched.
type ChecksumMismatchError struct {
	Algo     string
	Expected string
	Actual   string
}

func (e *ChecksumMismatchError) Error() string {
	return fmt.Sprintf("%s checksum mismatch: expected %s, got %s", e.Algo, e.Expected, e.Actual)
}

// FetchOptions configures FetchFile. Certificate verification cannot be turned
// off.
type FetchOptions struct {
	Resume           bool
	Replace          bool
	ExpectedChecksum string // "<algo>:<hex>" or bare hex
	HashAlgo         string // sha256 (default), sha384, sha512, sha1, md5, crc32
	MaxBytes         int64  // 0 is no limit
	Timeout          time.Duration
	MaxRedirects     int
	Headers          http.Header // optional custom request headers; Accept-Encoding stays identity

	rootCAs *x509.CertPool // tests only; nil is the system store
}

var sensitiveHeaderSubstrings = []string{
	"auth", "cookie", "token", "secret", "password", "passwd",
	"api-key", "apikey", "credential", "session", "signature",
	"x-amz-security", "bearer", "private-key",
}

// isValidHeaderName checks RFC 9110 field-name token characters (tchar).
func isValidHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && strings.IndexByte("!#$%&'*+-.^_`|~", c) < 0 {
			return false
		}
	}
	return true
}

// isValidHeaderValue rejects ASCII control characters except horizontal tab.
func isValidHeaderValue(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c < 0x20 && c != '\t') || c == 0x7f {
			return false
		}
	}
	return true
}

// ParseHeader parses and validates one "Name: Value" HTTP request header line.
// Validation errors never echo the header value.
func ParseHeader(raw string) (name, value string, err error) {
	colon := strings.IndexByte(raw, ':')
	if colon < 0 {
		return "", "", errors.New(`expected "Name: Value"`)
	}
	name = raw[:colon]
	if name == "" {
		return "", "", errors.New("header name must not be empty")
	}
	if !isValidHeaderName(name) {
		return "", "", errors.New("header name contains invalid characters")
	}
	value = strings.TrimSpace(raw[colon+1:])
	if !isValidHeaderValue(value) {
		return "", "", fmt.Errorf("header %q value contains invalid control characters", name)
	}
	return name, value, nil
}

// IsSensitiveHeader reports whether a header's value should be redacted from
// logs, history and command lines, or stripped on cross-origin/downgrade redirects.
func IsSensitiveHeader(name, value string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return true
	}
	if lower == "key" || strings.HasSuffix(lower, "-key") || strings.HasSuffix(lower, "_key") {
		return true
	}
	for _, s := range sensitiveHeaderSubstrings {
		if strings.Contains(lower, s) {
			return true
		}
	}
	lv := strings.ToLower(strings.TrimSpace(value))
	return strings.HasPrefix(lv, "bearer ") ||
		strings.HasPrefix(lv, "basic ") ||
		strings.HasPrefix(lv, "token ") ||
		strings.HasPrefix(lv, "digest ")
}

func validateHeaders(hdrs http.Header) error {
	for name, vals := range hdrs {
		if !isValidHeaderName(name) {
			return errors.New("header name contains invalid characters")
		}
		for _, val := range vals {
			if !isValidHeaderValue(val) {
				return fmt.Errorf("header %q value contains invalid control characters", name)
			}
		}
	}
	return nil
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

func isRedirectBoundary(from, to *url.URL) bool {
	if !strings.EqualFold(from.Hostname(), to.Hostname()) || effectivePort(from) != effectivePort(to) {
		return true
	}
	return strings.EqualFold(from.Scheme, "https") && !strings.EqualFold(to.Scheme, "https")
}

// FetchResult describes a published download.
type FetchResult struct {
	URL          string `json:"url"`
	FinalURL     string `json:"finalUrl"`
	Destination  string `json:"destination"`
	BytesWritten int64  `json:"bytesWritten"` // size of the published file
	Resumed      bool   `json:"resumed"`
	ResumedFrom  int64  `json:"resumedFrom,omitempty"`
	Algo         string `json:"algo"`
	Checksum     string `json:"checksum"`
	Verified     bool   `json:"verified"` // an expected checksum was given and matched
	LastModified string `json:"lastModified,omitempty"`
	ETag         string `json:"etag,omitempty"`
	ElapsedMs    int64  `json:"elapsedMs"`
}

type fetchMeta struct {
	URL          string `json:"url"`
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"lastModified,omitempty"`
	TotalBytes   int64  `json:"totalBytes"` // -1 when unknown
	WrittenBytes int64  `json:"writtenBytes"`
	UpdatedAt    string `json:"updatedAt"`
}

// FetchFile downloads one file. The bytes go to `<dst>.filedo-partial` and reach
// dstPath only complete, flushed and (when asked) checksum-verified.
func FetchFile(ctx context.Context, rawURL, dstPath string, opts FetchOptions) (FetchResult, error) {
	start := time.Now()
	res := FetchResult{URL: rawURL, FinalURL: rawURL, Destination: dstPath}
	u, err := parseWebURL(rawURL)
	if err != nil {
		return res, err
	}
	algo, expected, err := parseChecksum(opts.ExpectedChecksum, opts.HashAlgo)
	if err != nil {
		return res, err
	}
	if err := validateHeaders(opts.Headers); err != nil {
		return res, err
	}
	res.Algo = algo
	if dstPath == "" {
		return res, fmt.Errorf("destination must not be empty")
	}
	switch info, err := os.Lstat(dstPath); {
	case err == nil && info.IsDir():
		return res, fmt.Errorf("destination %q is a directory", dstPath)
	case err == nil && !opts.Replace:
		return res, fmt.Errorf("%q: %w", dstPath, fsx.ErrDestinationExists)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return res, err
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	unlock, err := lockDestination(dstPath)
	if err != nil {
		return res, err
	}
	defer unlock()

	if err := download(ctx, u, dstPath, opts, &res); err != nil {
		return res, err
	}

	partial := fsx.PartialName(dstPath)
	actual, err := hashFile(ctx, partial, algo)
	if err != nil {
		return res, err
	}
	res.Checksum = actual
	if expected != "" {
		if actual != expected {
			_ = os.Remove(partial)
			_ = os.Remove(partial + metaSuffix)
			return res, &ChecksumMismatchError{Algo: algo, Expected: expected, Actual: actual}
		}
		res.Verified = true
	}
	if err := os.Remove(partial + metaSuffix); err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, err
	}
	publish := fsx.RenameNoReplace
	if opts.Replace {
		publish = fsx.RenameReplace
	}
	if err := renameRetry(publish, partial, dstPath); err != nil {
		return res, err
	}
	res.ElapsedMs = time.Since(start).Milliseconds()
	return res, nil
}

// lockDestination keeps a second download from writing into the same partial.
// Windows removes the lock file when the handle closes, also after a crash.
func lockDestination(dstPath string) (func(), error) {
	name := fsx.SideName(dstPath, fsx.PartialSuffix+lockSuffix)
	p, err := windows.UTF16PtrFromString(fsx.LongPath(name))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if err != nil {
		return nil, fmt.Errorf("cannot lock %q (is another download writing it?): %w", dstPath, err)
	}
	return func() { _ = windows.CloseHandle(h) }, nil
}

// download leaves the complete content in the closed partial file. On a network
// failure the partial and its sidecar stay for a later resume.
func download(ctx context.Context, u *url.URL, dstPath string, opts FetchOptions, res *FetchResult) error {
	partialPath := fsx.PartialName(dstPath)
	metaPath := partialPath + metaSuffix

	var meta fetchMeta
	var offset int64
	if opts.Resume {
		if m, ok := readMeta(metaPath); ok && m.URL == res.URL {
			if info, err := os.Lstat(partialPath); err == nil && info.Mode().IsRegular() &&
				m.WrittenBytes > 0 && m.WrittenBytes <= info.Size() {
				meta, offset = m, m.WrittenBytes
			}
		}
	}
	// ask is where the server is asked to begin. With neither a mark of the
	// server nor a checksum to compare in the end, the tail of the partial is asked
	// for once more and compared, or the rest of a file that changed would be
	// joined to the old half (FILEDO-1383).
	ask := offset
	if offset > 0 && meta.ETag == "" && meta.LastModified == "" && opts.ExpectedChecksum == "" {
		if ask = offset - resumeOverlap; ask <= 0 {
			ask, offset = 0, 0
		}
	}

	visit := newVisitor(opts.rootCAs, opts.MaxRedirects, false)
	baseCheckRedirect := visit.client.CheckRedirect
	visit.client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := baseCheckRedirect(req, via); err != nil {
			return err
		}
		if len(via) > 0 && (isRedirectBoundary(via[0].URL, req.URL) || isRedirectBoundary(via[len(via)-1].URL, req.URL)) {
			for k, vals := range req.Header {
				sensitive := false
				for _, val := range vals {
					if IsSensitiveHeader(k, val) {
						sensitive = true
						break
					}
				}
				if sensitive {
					req.Header.Del(k)
				}
			}
		}
		return nil
	}
	transport := visit.client.Transport.(*http.Transport)
	transport.ResponseHeaderTimeout = DefaultWebTimeout

	get := func(from int64) (*http.Response, error) {
		visit.last = u
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		for k, vals := range opts.Headers {
			for _, val := range vals {
				if strings.EqualFold(k, "Host") {
					req.Host = val
				} else {
					req.Header.Add(k, val)
				}
			}
		}
		req.Header.Set("Accept-Encoding", "identity")
		if from > 0 {
			req.Header.Set("Range", "bytes="+strconv.FormatInt(from, 10)+"-")
			// A weak ETag is not allowed in If-Range.
			if meta.ETag != "" && !strings.HasPrefix(meta.ETag, "W/") {
				req.Header.Set("If-Range", meta.ETag)
			} else if meta.LastModified != "" {
				req.Header.Set("If-Range", meta.LastModified)
			}
		}
		resp, err := visit.client.Do(req)
		if err == nil {
			res.FinalURL = resp.Request.URL.String()
		}
		return resp, err
	}

	resp, err := get(ask)
	if err != nil {
		return err
	}
	defer func() { resp.Body.Close() }()

	if offset > 0 {
		from, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
		restart := false
		switch resp.StatusCode {
		case http.StatusPartialContent:
			restart = !ok || from != ask || (meta.TotalBytes >= 0 && total >= 0 && total != meta.TotalBytes) ||
				validatorChanged(meta.ETag, resp.Header.Get("ETag")) ||
				validatorChanged(meta.LastModified, resp.Header.Get("Last-Modified"))
			if !restart && ask < offset {
				same, err := sameTail(partialPath, ask, offset-ask, resp)
				if err != nil {
					return fmt.Errorf("download interrupted at %d bytes: %w", offset, err)
				}
				restart = !same
			}
		case http.StatusRequestedRangeNotSatisfiable:
			if ok && total == offset && (meta.TotalBytes < 0 || meta.TotalBytes == offset) {
				if opts.MaxBytes > 0 && offset > opts.MaxBytes {
					return ErrTooLarge
				}
				// The partial already holds everything.
				p, err := fsx.OpenPartialForResume(dstPath, offset)
				if err != nil {
					return err
				}
				res.Resumed, res.ResumedFrom, res.BytesWritten = true, offset, offset
				res.LastModified, res.ETag = meta.LastModified, meta.ETag
				return p.SyncAndClose(time.Time{})
			}
			restart = true
		}
		if restart {
			resp.Body.Close()
			offset, ask = 0, 0
			again, err := get(0)
			if err != nil {
				return err // resp stays the closed one for the deferred Close
			}
			resp = again
		}
	}

	total := int64(-1)
	switch {
	case resp.StatusCode == http.StatusPartialContent && offset > 0:
		_, total, _ = parseContentRange(resp.Header.Get("Content-Range"))
	case resp.StatusCode == http.StatusOK:
		offset, ask = 0, 0
		total = resp.ContentLength
	default:
		return fmt.Errorf("download failed: HTTP %s", resp.Status)
	}
	if opts.MaxBytes > 0 && (total > opts.MaxBytes || ask+resp.ContentLength > opts.MaxBytes) {
		return ErrTooLarge
	}

	var p *fsx.PartialFile
	if offset > 0 {
		p, err = fsx.OpenPartialForResume(dstPath, offset)
		res.Resumed, res.ResumedFrom = true, offset
	} else {
		if err := os.Remove(metaPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		p, err = fsx.CreatePartial(dstPath)
		meta = fetchMeta{
			URL:          res.URL,
			ETag:         resp.Header.Get("ETag"),
			LastModified: resp.Header.Get("Last-Modified"),
		}
	}
	if err != nil {
		return err
	}
	res.LastModified, res.ETag = meta.LastModified, meta.ETag
	if v := resp.Header.Get("Last-Modified"); v != "" {
		res.LastModified = v
	}
	if v := resp.Header.Get("ETag"); v != "" {
		res.ETag = v
	}
	meta.TotalBytes = total

	written, checkpoint := offset, offset
	save := func() error {
		if err := p.Sync(); err != nil {
			return err
		}
		meta.WrittenBytes, checkpoint = written, written
		return writeMeta(metaPath, meta)
	}
	keep := func(cause error) error {
		if written == 0 { // nothing to go on from
			p.Abort()
			_ = os.Remove(metaPath)
			return cause
		}
		saveErr := save()
		return errors.Join(cause, saveErr, p.CloseKeep())
	}
	if err := save(); err != nil {
		return keep(err)
	}

	buf := make([]byte, 128<<10)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if opts.MaxBytes > 0 && written+int64(n) > opts.MaxBytes {
				p.Abort()
				_ = os.Remove(metaPath)
				return ErrTooLarge
			}
			m, err := p.Write(buf[:n])
			written += int64(m)
			if err != nil {
				return keep(err)
			}
			if written-checkpoint >= fetchCheckpoint {
				if err := save(); err != nil {
					return keep(err)
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return keep(fmt.Errorf("download interrupted at %d bytes: %w", written, readErr))
		}
	}
	if total >= 0 && written != total {
		return keep(fmt.Errorf("download incomplete: %d of %d bytes", written, total))
	}
	if err := save(); err != nil {
		return keep(err)
	}
	res.BytesWritten = written
	return p.SyncAndClose(time.Time{})
}

// sameTail compares size bytes of the partial from position at with the next
// bytes of the answer. An error is a broken connection: the partial stays.
func sameTail(partial string, at, size int64, resp *http.Response) (bool, error) {
	if resp.ContentLength >= 0 && resp.ContentLength < size {
		return false, nil // the file on the server is shorter now
	}
	want := make([]byte, size)
	if _, err := io.ReadFull(resp.Body, want); err != nil {
		if resp.ContentLength < 0 && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
			return false, nil
		}
		return false, err
	}
	f, err := os.Open(partial)
	if err != nil {
		return false, err
	}
	defer f.Close()
	have := make([]byte, size)
	if _, err := f.ReadAt(have, at); err != nil {
		return false, err
	}
	return bytes.Equal(have, want), nil
}

// validatorChanged catches a changed file behind a server that ignored If-Range,
// or behind a weak ETag, which If-Range cannot carry.
func validatorChanged(stored, now string) bool {
	return stored != "" && now != "" && stored != now
}

// parseContentRange reads "bytes <from>-<to>/<total>" or "bytes */<total>".
// from is -1 in the second form, total is -1 when it is "*".
func parseContentRange(s string) (from, total int64, ok bool) {
	rest, found := strings.CutPrefix(s, "bytes ")
	span, size, slash := strings.Cut(rest, "/")
	if !found || !slash {
		return -1, -1, false
	}
	from, total = -1, -1
	var err error
	if size != "*" {
		if total, err = strconv.ParseInt(size, 10, 64); err != nil {
			return -1, -1, false
		}
	}
	if span != "*" {
		first, _, dash := strings.Cut(span, "-")
		if from, err = strconv.ParseInt(first, 10, 64); err != nil || !dash {
			return -1, -1, false
		}
	}
	return from, total, true
}

func readMeta(path string) (fetchMeta, bool) {
	var m fetchMeta
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &m) != nil {
		return fetchMeta{}, false
	}
	return m, true
}

func writeMeta(path string, m fetchMeta) error {
	m.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return renameRetry(fsx.RenameReplace, tmp, path)
}

// renameRetry waits out the short hold a scanner or indexer puts on a file that
// was just written.
func renameRetry(rename func(src, dst string) error, src, dst string) error {
	err := rename(src, dst)
	for wait := 10 * time.Millisecond; wait <= 640*time.Millisecond; wait *= 2 {
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			break
		}
		time.Sleep(wait)
		err = rename(src, dst)
	}
	return err
}

var hashHexLen = map[string]int{"sha256": 64, "sha384": 96, "sha512": 128, "sha1": 40, "md5": 32, "crc32": 8}

func parseChecksum(expected, algo string) (string, string, error) {
	algo = strings.ToLower(strings.TrimSpace(algo))
	sum := strings.ToLower(strings.TrimSpace(expected))
	if prefix, rest, found := strings.Cut(sum, ":"); found {
		if algo != "" && algo != prefix {
			return "", "", fmt.Errorf("checksum algorithm %q contradicts %q", prefix, algo)
		}
		if rest == "" {
			return "", "", fmt.Errorf("checksum has no value")
		}
		algo, sum = prefix, rest
	}
	if algo == "" && sum != "" {
		for name, length := range hashHexLen {
			if len(sum) == length {
				algo = name
			}
		}
		if algo == "" {
			return "", "", fmt.Errorf("cannot tell the algorithm of a %d-character checksum", len(sum))
		}
	}
	if algo == "" {
		algo = "sha256"
	}
	length, known := hashHexLen[algo]
	if !known {
		return "", "", fmt.Errorf("unsupported checksum algorithm %q", algo)
	}
	if sum != "" {
		if _, err := hex.DecodeString(sum); err != nil || len(sum) != length {
			return "", "", fmt.Errorf("%s checksum must be %d hex characters", algo, length)
		}
	}
	return algo, sum, nil
}

// hashFile reads the whole partial back, so resumed bytes are verified too.
func hashFile(ctx context.Context, path, algo string) (string, error) {
	var h hash.Hash
	switch algo {
	case "sha384":
		h = sha512.New384()
	case "sha512":
		h = sha512.New()
	case "sha1":
		h = sha1.New()
	case "md5":
		h = md5.New()
	case "crc32":
		h = crc32.NewIEEE()
	default:
		h = sha256.New()
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}
