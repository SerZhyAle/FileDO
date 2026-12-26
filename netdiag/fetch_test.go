//go:build windows

package netdiag

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"filedo/fsx"
)

var fetchBody = bytes.Repeat([]byte("filedo-verified-fetch;"), 4096)

func bodySum() string {
	s := sha256.Sum256(fetchBody)
	return hex.EncodeToString(s[:])
}

// bodyServer serves fetchBody with Range support. While *cut is true it drops
// the connection half way.
func bodyServer(t *testing.T, cut *bool, ranges *[]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ranges != nil {
			*ranges = append(*ranges, r.Header.Get("Range"))
		}
		w.Header().Set("ETag", `"v1"`)
		if cut != nil && *cut {
			w.Header().Set("Content-Length", strconv.Itoa(len(fetchBody)))
			w.Write(fetchBody[:len(fetchBody)/2])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		http.ServeContent(w, r, "f.bin", time.Time{}, bytes.NewReader(fetchBody))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// onlyFiles fails when dir holds anything but the named files.
func onlyFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if len(got) != len(names) {
		t.Fatalf("folder holds %v, want %v", got, names)
	}
	for i := range names {
		if got[i] != names[i] {
			t.Fatalf("folder holds %v, want %v", got, names)
		}
	}
}

func wantContent(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("%s: %d bytes, err %v, want %d bytes", path, len(got), err, len(want))
	}
}

func TestFetchFile_PublishesVerifiedAndRefusesExisting(t *testing.T) {
	srv := bodyServer(t, nil, nil)
	dir := t.TempDir()
	dst := filepath.Join(dir, "f.bin")

	res, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{ExpectedChecksum: "SHA256:" + bodySum()})
	if err != nil || !res.Verified || res.BytesWritten != int64(len(fetchBody)) {
		t.Fatalf("res %+v err %v", res, err)
	}
	wantContent(t, dst, fetchBody)
	onlyFiles(t, dir, "f.bin")

	if _, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{}); !errors.Is(err, fsx.ErrDestinationExists) {
		t.Fatalf("want ErrDestinationExists, got %v", err)
	}
	if _, err := FetchFile(context.Background(), srv.URL, dir, FetchOptions{Replace: true}); err == nil {
		t.Fatal("a directory destination was accepted")
	}
	if _, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{Replace: true}); err != nil {
		t.Fatal(err)
	}
	onlyFiles(t, dir, "f.bin")
}

func TestFetchFile_MismatchLeavesNothingAndKeepsOldDestination(t *testing.T) {
	srv := bodyServer(t, nil, nil)
	dir := t.TempDir()
	dst := filepath.Join(dir, "f.bin")

	_, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{ExpectedChecksum: "00000000"})
	var mismatch *ChecksumMismatchError
	if !errors.As(err, &mismatch) || mismatch.Algo != "crc32" {
		t.Fatalf("want crc32 mismatch, got %v", err)
	}
	onlyFiles(t, dir)

	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = FetchFile(context.Background(), srv.URL, dst, FetchOptions{Replace: true, ExpectedChecksum: "00000000"})
	if !errors.As(err, &mismatch) {
		t.Fatalf("want mismatch, got %v", err)
	}
	wantContent(t, dst, []byte("old"))
	onlyFiles(t, dir, "f.bin")
}

func TestFetchFile_ResumesWithRange(t *testing.T) {
	cut := true
	var ranges []string
	srv := bodyServer(t, &cut, &ranges)
	dir := t.TempDir()
	dst := filepath.Join(dir, "f.bin")

	if _, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{}); err == nil {
		t.Fatal("a cut download succeeded")
	}
	onlyFiles(t, dir, "f.bin.filedo-partial", "f.bin.filedo-partial.meta")

	cut = false
	res, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{Resume: true, ExpectedChecksum: bodySum()})
	if err != nil || !res.Resumed || res.ResumedFrom <= 0 || !res.Verified {
		t.Fatalf("res %+v err %v", res, err)
	}
	if want := "bytes=" + strconv.FormatInt(res.ResumedFrom, 10) + "-"; ranges[len(ranges)-1] != want {
		t.Fatalf("Range %q, want %q", ranges[len(ranges)-1], want)
	}
	wantContent(t, dst, fetchBody)
	onlyFiles(t, dir, "f.bin")
}

func TestFetchFile_RestartsOn200And416(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusRequestedRangeNotSatisfiable} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Range") != "" && status == http.StatusRequestedRangeNotSatisfiable {
				w.WriteHeader(status)
				return
			}
			w.Write(fetchBody)
		}))
		dir := t.TempDir()
		dst := filepath.Join(dir, "f.bin")
		partial := dst + fsx.PartialSuffix
		if err := os.WriteFile(partial, []byte("stale-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := writeMeta(partial+metaSuffix, fetchMeta{URL: srv.URL, TotalBytes: -1, WrittenBytes: 11}); err != nil {
			t.Fatal(err)
		}
		res, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{Resume: true})
		if err != nil || res.Resumed {
			t.Fatalf("status %d: res %+v err %v", status, res, err)
		}
		wantContent(t, dst, fetchBody)
		onlyFiles(t, dir, "f.bin")
		srv.Close()
	}
}

// A weak ETag cannot go into If-Range, so the server answers 206 for the new
// content and only its ETag shows that the partial is stale.
func TestFetchFile_RestartsWhenFileChangedBehindWeakETag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `W/"v2"`)
		http.ServeContent(w, r, "f.bin", time.Time{}, bytes.NewReader(fetchBody))
	}))
	defer srv.Close()
	dir := t.TempDir()
	dst := filepath.Join(dir, "f.bin")
	partial := dst + fsx.PartialSuffix
	if err := os.WriteFile(partial, []byte("stale-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	meta := fetchMeta{URL: srv.URL, ETag: `W/"v1"`, TotalBytes: int64(len(fetchBody)), WrittenBytes: 11}
	if err := writeMeta(partial+metaSuffix, meta); err != nil {
		t.Fatal(err)
	}
	res, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{Resume: true})
	if err != nil || res.Resumed {
		t.Fatalf("res %+v err %v", res, err)
	}
	wantContent(t, dst, fetchBody)
	onlyFiles(t, dir, "f.bin")
}

// Without ETag and Last-Modified only the bytes themselves show that the file
// on the server is another one, also when its length is the same.
func TestFetchFile_ComparesTheTailWithoutValidators(t *testing.T) {
	old := bytes.Repeat([]byte("0123456789abcdef"), 20000)
	for name, now := range map[string][]byte{
		"same":    old,
		"changed": bytes.Repeat([]byte("fedcba9876543210"), 20000),
		"shorter": old[:150001],
	} {
		var ranges []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ranges = append(ranges, r.Header.Get("Range"))
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(now))
		}))
		dir := t.TempDir()
		dst := filepath.Join(dir, "f.bin")
		partial := dst + fsx.PartialSuffix
		if err := os.WriteFile(partial, old[:200000], 0o644); err != nil {
			t.Fatal(err)
		}
		if err := writeMeta(partial+metaSuffix, fetchMeta{URL: srv.URL, TotalBytes: -1, WrittenBytes: 200000}); err != nil {
			t.Fatal(err)
		}
		res, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{Resume: true})
		if err != nil || res.Resumed != (name == "same") || res.BytesWritten != int64(len(now)) {
			t.Fatalf("%s: res %+v err %v ranges %q", name, res, err, ranges)
		}
		if want := "bytes=" + strconv.Itoa(200000-resumeOverlap) + "-"; ranges[0] != want {
			t.Fatalf("%s: first range %q, want %q", name, ranges[0], want)
		}
		wantContent(t, dst, now)
		onlyFiles(t, dir, "f.bin")
		srv.Close()
	}
}

func TestFetchFile_MaxBytesAndStrictTLS(t *testing.T) {
	srv := bodyServer(t, nil, nil)
	dir := t.TempDir()
	dst := filepath.Join(dir, "f.bin")
	if _, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{MaxBytes: 100}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("want ErrTooLarge, got %v", err)
	}
	onlyFiles(t, dir)

	bad, pool := tlsServer(t, time.Now().Add(-time.Hour), func(w http.ResponseWriter, r *http.Request) {
		w.Write(fetchBody)
	})
	if _, err := FetchFile(context.Background(), bad.URL, dst, FetchOptions{rootCAs: pool}); err == nil {
		t.Fatal("an expired certificate was accepted")
	}
	onlyFiles(t, dir)
}

func TestFetchFile_CompletePartialFailedRestartAndLock(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gone" {
			if calls++; calls > 1 {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		http.ServeContent(w, r, "f.bin", time.Time{}, bytes.NewReader(fetchBody))
	}))
	defer srv.Close()
	dir := t.TempDir()
	dst := filepath.Join(dir, "f.bin")
	partial := dst + fsx.PartialSuffix
	stage := func(url string) {
		t.Helper()
		if err := os.WriteFile(partial, fetchBody, 0o644); err != nil {
			t.Fatal(err)
		}
		size := int64(len(fetchBody))
		if err := writeMeta(partial+metaSuffix, fetchMeta{URL: url, TotalBytes: size, WrittenBytes: size}); err != nil {
			t.Fatal(err)
		}
	}

	stage(srv.URL + "/gone")
	if _, err := FetchFile(context.Background(), srv.URL+"/gone", dst, FetchOptions{Resume: true}); err == nil {
		t.Fatal("a failed restart succeeded")
	}
	onlyFiles(t, dir, "f.bin.filedo-partial", "f.bin.filedo-partial.meta")

	unlock, err := lockDestination(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{}); err == nil {
		t.Fatal("a locked destination was written")
	}
	unlock()

	stage(srv.URL)
	res, err := FetchFile(context.Background(), srv.URL, dst, FetchOptions{Resume: true, ExpectedChecksum: bodySum()})
	if err != nil || !res.Resumed || !res.Verified {
		t.Fatalf("complete partial: res %+v err %v", res, err)
	}
	wantContent(t, dst, fetchBody)
	onlyFiles(t, dir, "f.bin")
}

func TestParseHeaderAndSensitivity(t *testing.T) {
	name, val, err := ParseHeader("Accept: application/vnd.github+json ")
	if err != nil || name != "Accept" || val != "application/vnd.github+json" {
		t.Fatalf("valid header: name=%q val=%q err=%v", name, val, err)
	}
	name, val, err = ParseHeader("X-Empty:")
	if err != nil || name != "X-Empty" || val != "" {
		t.Fatalf("empty value header: name=%q val=%q err=%v", name, val, err)
	}
	for _, bad := range []string{
		"no-colon-secret",
		": value",
		"Bad Name: value",
		"X-Bad : value",
		"X-CRLF: ok\r\nEvil: injected",
		"X-LF: a\nb",
		"X-Nul: a\x00b",
	} {
		if _, _, err := ParseHeader(bad); err == nil {
			t.Errorf("ParseHeader(%q) succeeded, want error", bad)
		} else if bad != "" && err.Error() == bad {
			t.Errorf("ParseHeader(%q) echoed raw input: %v", bad, err)
		}
	}
	if !IsSensitiveHeader("Authorization", "Bearer abc") ||
		!IsSensitiveHeader("X-Api-Key", "k") ||
		!IsSensitiveHeader("Cookie", "a=b") ||
		!IsSensitiveHeader("Private-Token", "t") ||
		!IsSensitiveHeader("X-Custom", "Bearer secret") ||
		IsSensitiveHeader("User-Agent", "FileDO/1.0") ||
		IsSensitiveHeader("Accept", "application/vnd.github+json") {
		t.Fatalf("IsSensitiveHeader classification mismatch")
	}
}

func TestFetchFile_CustomHeadersAndRedirectStrip(t *testing.T) {
	var targetAuth, targetKey, targetUA string
	var targetAccept []string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetAuth = r.Header.Get("Authorization")
		targetKey = r.Header.Get("X-Api-Key")
		targetUA = r.Header.Get("User-Agent")
		targetAccept = append([]string(nil), r.Header.Values("Accept")...)
		_, _ = w.Write(fetchBody)
	}))
	defer target.Close()

	var sameAuth, sameUA string
	var sameAccept []string
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, target.URL+"/asset", http.StatusFound)
			return
		}
		sameAuth = r.Header.Get("Authorization")
		sameUA = r.Header.Get("User-Agent")
		sameAccept = append([]string(nil), r.Header.Values("Accept")...)
		_, _ = w.Write(fetchBody)
	}))
	defer src.Close()

	hdrs := make(http.Header)
	hdrs.Add("User-Agent", "FileDO-Test/1.0")
	hdrs.Add("Accept", "application/vnd.github+json")
	hdrs.Add("Accept", "application/octet-stream")
	hdrs.Add("Authorization", "Bearer top-secret-token")
	hdrs.Add("X-Api-Key", "api-key-secret")

	dst := filepath.Join(t.TempDir(), "direct.bin")
	if _, err := FetchFile(context.Background(), src.URL+"/direct", dst, FetchOptions{Headers: hdrs}); err != nil {
		t.Fatal(err)
	}
	if sameAuth != "Bearer top-secret-token" || sameUA != "FileDO-Test/1.0" || len(sameAccept) != 2 {
		t.Fatalf("direct headers: auth=%q ua=%q accept=%v", sameAuth, sameUA, sameAccept)
	}

	dst2 := filepath.Join(t.TempDir(), "redir.bin")
	if _, err := FetchFile(context.Background(), src.URL+"/redirect", dst2, FetchOptions{Headers: hdrs}); err != nil {
		t.Fatal(err)
	}
	if targetAuth != "" || targetKey != "" {
		t.Fatalf("sensitive headers leaked across redirect: auth=%q key=%q", targetAuth, targetKey)
	}
	if targetUA != "FileDO-Test/1.0" || len(targetAccept) != 2 {
		t.Fatalf("non-sensitive headers on redirect: ua=%q accept=%v", targetUA, targetAccept)
	}

	bad := make(http.Header)
	bad.Add("X-Evil", "a\r\nb")
	if _, err := FetchFile(context.Background(), src.URL+"/direct", filepath.Join(t.TempDir(), "bad.bin"), FetchOptions{Headers: bad}); err == nil {
		t.Fatal("invalid header value was accepted")
	}
}

func TestFetchFile_ReportsLastModifiedAndETag(t *testing.T) {
	const wantModified = "Wed, 25 Dec 2024 04:00:00 GMT"
	const wantETag = `"cat-v1"`

	// Fresh download with both headers.
	withHdrs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified", wantModified)
		w.Header().Set("ETag", wantETag)
		_, _ = w.Write(fetchBody)
	}))
	defer withHdrs.Close()
	res, err := FetchFile(context.Background(), withHdrs.URL, filepath.Join(t.TempDir(), "with.bin"), FetchOptions{})
	if err != nil || res.LastModified != wantModified || res.ETag != wantETag {
		t.Fatalf("with headers: res=%+v err=%v", res, err)
	}

	// Fresh download without headers keeps them empty.
	noHdrs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(fetchBody)
	}))
	defer noHdrs.Close()
	res, err = FetchFile(context.Background(), noHdrs.URL, filepath.Join(t.TempDir(), "none.bin"), FetchOptions{})
	if err != nil || res.LastModified != "" || res.ETag != "" {
		t.Fatalf("without headers: res=%+v err=%v", res, err)
	}

	// Resumed 206 that omits validator headers keeps the ones saved in meta.
	omitOn206 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 10-"+strconv.Itoa(len(fetchBody)-1)+"/"+strconv.Itoa(len(fetchBody)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(fetchBody[10:])
	}))
	defer omitOn206.Close()
	dst := filepath.Join(t.TempDir(), "omit.bin")
	partial := dst + fsx.PartialSuffix
	if err := os.WriteFile(partial, fetchBody[:10], 0o644); err != nil {
		t.Fatal(err)
	}
	meta := fetchMeta{URL: omitOn206.URL, LastModified: wantModified, ETag: wantETag, TotalBytes: int64(len(fetchBody)), WrittenBytes: 10}
	if err := writeMeta(partial+metaSuffix, meta); err != nil {
		t.Fatal(err)
	}
	res, err = FetchFile(context.Background(), omitOn206.URL, dst, FetchOptions{Resume: true})
	if err != nil || !res.Resumed || res.LastModified != wantModified || res.ETag != wantETag {
		t.Fatalf("resume omitting headers: res=%+v err=%v", res, err)
	}

	// Resumed 206 carrying headers fills them when meta had none.
	sendOn206 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified", wantModified)
		w.Header().Set("ETag", wantETag)
		http.ServeContent(w, r, "f.bin", time.Time{}, bytes.NewReader(fetchBody))
	}))
	defer sendOn206.Close()
	dst2 := filepath.Join(t.TempDir(), "send.bin")
	partial2 := dst2 + fsx.PartialSuffix
	if err := os.WriteFile(partial2, fetchBody[:10], 0o644); err != nil {
		t.Fatal(err)
	}
	meta2 := fetchMeta{URL: sendOn206.URL, TotalBytes: int64(len(fetchBody)), WrittenBytes: 10}
	if err := writeMeta(partial2+metaSuffix, meta2); err != nil {
		t.Fatal(err)
	}
	res, err = FetchFile(context.Background(), sendOn206.URL, dst2, FetchOptions{Resume: true, ExpectedChecksum: bodySum()})
	if err != nil || !res.Resumed || res.LastModified != wantModified || res.ETag != wantETag {
		t.Fatalf("resume sending headers: res=%+v err=%v", res, err)
	}

	// Already-complete 416 keeps headers saved in meta.
	done416 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes */"+strconv.Itoa(len(fetchBody)))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	}))
	defer done416.Close()
	dst3 := filepath.Join(t.TempDir(), "done.bin")
	partial3 := dst3 + fsx.PartialSuffix
	if err := os.WriteFile(partial3, fetchBody, 0o644); err != nil {
		t.Fatal(err)
	}
	meta3 := fetchMeta{URL: done416.URL, LastModified: wantModified, ETag: wantETag, TotalBytes: int64(len(fetchBody)), WrittenBytes: int64(len(fetchBody))}
	if err := writeMeta(partial3+metaSuffix, meta3); err != nil {
		t.Fatal(err)
	}
	res, err = FetchFile(context.Background(), done416.URL, dst3, FetchOptions{Resume: true})
	if err != nil || !res.Resumed || res.LastModified != wantModified || res.ETag != wantETag {
		t.Fatalf("416 complete partial: res=%+v err=%v", res, err)
	}
}
