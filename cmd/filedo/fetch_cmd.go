//go:build windows

package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"filedo/fsx"
	"filedo/netdiag"
)

// Web check and verified download (FILEDO-1243):
//
//	filedo fetch check <url> [--method <HEAD|GET>] [--timeout <dur>] [--max-redirects <N>] [--no-follow] [--json] [nohist]
//	filedo fetch get <url> <dst> [--expect <hex>|--sha256 <hex>|--sha384 <hex>|--sha512 <hex>|--sha1 <hex>|--md5 <hex>|--crc32 <hex>]
//	    [--algo <name>] [--header "<Name>: <Value>"]... [--resume] [--replace] [--timeout <dur>] [--max-redirects <N>] [--max-bytes <size>] [--json] [nohist]
//
// --resume and --max-bytes are extracted by the dispatcher like on every verb.
//
// Exit codes:
//   - 0: check: the server answered (valid TLS); get: the file is published
//   - 1: check: invalid or expired TLS certificate; get: checksum mismatch
//   - 10: usage error, or a download larger than --max-bytes
//   - 14: get: the destination exists and --replace was not given
//   - 15: network, DNS, HTTP or timeout failure (get: also TLS)
//   - 16: stopped by the caller

// fetchCheckURL is replaced by tests: netdiag trusts only the system store.
var fetchCheckURL = netdiag.CheckURL

const fetchUsage = "usage: filedo fetch check <url> | filedo fetch get <url> <dst>"

type fetchOpts struct {
	sub          string // "check" or "get"
	url          string
	dst          string
	method       string
	noFollow     bool
	timeout      time.Duration
	maxRedirects int
	expected     string // "<algo>:<hex>" or bare hex
	algo         string
	replace      bool
	headers      http.Header
}

var fetchHashLen = map[string]int{"sha256": 64, "sha384": 96, "sha512": 128, "sha1": 40, "md5": 32, "crc32": 8}

func parseFetchArgs(args []string) (*fetchOpts, error) {
	if len(args) == 0 {
		return nil, exitClassf(10, "fetch needs a sub-command; %s", fetchUsage)
	}
	o := &fetchOpts{sub: strings.ToLower(args[0])}
	if o.sub != "check" && o.sub != "get" {
		return nil, exitClassf(10, "unknown fetch sub-command %q; %s", args[0], fetchUsage)
	}
	var positionals []string
	sums := 0
	endOpts := false
	for i := 1; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			positionals = append(positionals, tok)
			continue
		}
		if isNoHistToken(tok) {
			continue
		}
		if !strings.HasPrefix(tok, "-") {
			positionals = append(positionals, tok)
			continue
		}
		key, inline, hasEq := splitFlagToken(tok)
		value := func() (string, error) { return consumeFlagValue(args, &i, key, inline, hasEq) }
		var err error
		var v string
		switch {
		case key == "--timeout":
			if v, err = value(); err == nil {
				if o.timeout, err = parseWaitDuration(v); err != nil {
					err = exitClassf(10, "%s: %v", key, err)
				}
			}
		case key == "--max-redirects":
			if v, err = value(); err == nil {
				n, nerr := strconv.Atoi(strings.TrimSpace(v))
				if nerr != nil || n < 1 {
					err = exitClassf(10, "%s must be a positive whole number, got %q (use --no-follow on fetch check to follow none)", key, v)
				}
				o.maxRedirects = n
			}
		case key == "--method" && o.sub == "check":
			if v, err = value(); err == nil {
				o.method = strings.ToUpper(strings.TrimSpace(v))
				if o.method != "HEAD" && o.method != "GET" {
					err = exitClassf(10, "--method takes HEAD or GET, got %q", v)
				}
			}
		case key == "--no-follow" && o.sub == "check" && !hasEq:
			o.noFollow = true
		case key == "--replace" && o.sub == "get" && !hasEq:
			o.replace = true
		case key == "--header" && o.sub == "get":
			if v, err = value(); err == nil {
				name, hv, herr := netdiag.ParseHeader(v)
				if herr != nil {
					err = exitClassf(10, "--header: %v", herr)
				} else {
					if o.headers == nil {
						o.headers = make(http.Header)
					}
					o.headers.Add(name, hv)
				}
			}
		case key == "--algo" && o.sub == "get":
			if v, err = value(); err == nil {
				o.algo = strings.ToLower(strings.TrimSpace(v))
				if fetchHashLen[o.algo] == 0 {
					err = exitClassf(10, "--algo takes sha256, sha384, sha512, sha1, md5 or crc32, got %q", v)
				}
			}
		case o.sub == "get" && (key == "--expect" || fetchHashLen[strings.TrimPrefix(key, "--")] != 0):
			if v, err = value(); err == nil {
				sums++
				o.expected = strings.ToLower(strings.TrimSpace(v))
				if key != "--expect" {
					o.expected = strings.TrimPrefix(key, "--") + ":" + o.expected
				}
			}
		default:
			err = exitClassf(10, "unknown option %q for fetch %s", tok, o.sub)
		}
		if err != nil {
			return nil, err
		}
	}

	want := 1
	if o.sub == "get" {
		want = 2
	}
	if len(positionals) != want {
		return nil, exitClassf(10, "fetch %s takes %d argument(s), got %d; %s", o.sub, want, len(positionals), fetchUsage)
	}
	o.url = positionals[0]
	u, err := url.Parse(o.url)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, exitClassf(10, "fetch needs an http:// or https:// address with a host")
	}
	if u.User != nil {
		return nil, exitClassf(10, "the URL must not carry a user name or password")
	}
	if o.sub == "check" {
		return o, nil
	}

	if sums > 1 {
		return nil, exitClassf(10, "give one expected checksum, not %d", sums)
	}
	if sums == 1 {
		if err := checkFetchSum(o.expected, o.algo); err != nil {
			return nil, err
		}
	}
	raw := fsx.Typed(positionals[1])
	if raw == "" {
		return nil, exitClassf(10, "the destination must not be empty")
	}
	if err := refuseRawDeviceOrAbs(raw); err != nil {
		return nil, err
	}
	if o.dst, err = fsx.Abs(raw); err != nil {
		return nil, exitClassf(10, "cannot resolve destination %q: %v", raw, err)
	}
	return o, nil
}

// checkFetchSum refuses a malformed expected checksum before anything is asked
// of the network.
func checkFetchSum(expected, algo string) error {
	sum := expected
	if prefix, rest, found := strings.Cut(expected, ":"); found {
		if algo != "" && algo != prefix {
			return exitClassf(10, "--algo %s contradicts the %s checksum", algo, prefix)
		}
		algo, sum = prefix, rest
	}
	known := false
	for name, length := range fetchHashLen {
		if len(sum) == length && (algo == "" || algo == name) {
			known = true
		}
	}
	if _, err := hex.DecodeString(sum); err != nil || !known {
		return exitClassf(10, "the expected checksum must be 64 (sha256), 96 (sha384), 128 (sha512), 40 (sha1), 32 (md5) or 8 (crc32) hex characters matching its algorithm")
	}
	return nil
}

func handleFetchCommand(args []string, hl *HistoryLogger) error {
	full := append([]string{"fetch"}, args...)
	opts, err := parseFetchArgs(args)
	if err != nil {
		usageFailure("fetch", full, "%v", err)
		return err
	}
	verb := "fetch " + opts.sub
	kind := runActs
	if opts.sub == "check" {
		kind = runJudges
	}
	hl.SetCommand("fetch", opts.url, opts.sub)
	beginRun(kind, verb, opts.url, full)

	// A download writes, so an --atomic or --dry-run inherited from a batch is
	// refused too; the read-only refusals let an inherited mode pass.
	if opts.sub == "get" {
		if isAtomicMode() {
			return refuseAtomicIrreversible(verb, "a finished download cannot be rolled back")
		}
		if isDryRun() {
			return exitClassf(10, "--dry-run does not apply to %s: nothing can be planned without downloading", verb)
		}
	} else {
		why := "checking a web address is read-only"
		if aErr := refuseAtomicOnReadOnly(verb, why); aErr != nil {
			return aErr
		}
		if isDryRun() {
			return refuseDryRunOnReadOnly(verb, why)
		}
	}
	if perr := refusePlanOutUnsupported(verb); perr != nil {
		return perr
	}
	resume := activeResume()
	if resume.Reset || (opts.sub == "check" && resume.Resume) {
		return exitClassf(10, "%s does not take --reset; --resume belongs to fetch get", verb)
	}
	restoreModes, rmErr := applyPendingRunModes(verb)
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	if opts.sub == "check" {
		return runFetchCheck(opts)
	}
	return runFetchGet(opts, resume.Resume)
}

// fetchData flattens a netdiag result into result.data.
func fetchData(v interface{}) map[string]interface{} {
	m := map[string]interface{}{}
	if raw, err := json.Marshal(v); err == nil {
		_ = json.Unmarshal(raw, &m)
	}
	return m
}

func runFetchCheck(o *fetchOpts) error {
	ctx := inspectContext()
	runStep("fetch check", "Asking "+o.url)
	res, err := fetchCheckURL(ctx, o.url, netdiag.WebCheckOptions{
		Method:       o.method,
		Timeout:      o.timeout,
		MaxRedirects: o.maxRedirects,
		NoFollow:     o.noFollow,
	})
	if err != nil && (inspectStopped() || ctx.Err() != nil) {
		return context.Canceled
	}
	badCert := res.TLS != nil && !res.TLS.Valid
	if err != nil && !badCert {
		return exitClassf(15, "fetch check: %v", err)
	}

	runNumber("elapsedMs", res.ElapsedMs)
	if res.StatusCode != 0 {
		runNumber("statusCode", res.StatusCode)
	}
	runSetData(fetchData(res))

	if !jsonOutputMode {
		if res.StatusCode != 0 {
			fmt.Printf("Status:         %s\n", res.Status)
		}
		fmt.Printf("Final URL:      %s\n", res.FinalURL)
		for _, h := range res.Redirects {
			fmt.Printf("Redirect:       %d %s -> %s\n", h.StatusCode, h.URL, h.Location)
		}
		if res.StatusCode != 0 {
			length := "unknown"
			if res.ContentLength >= 0 {
				length = fmt.Sprintf("%d bytes", res.ContentLength)
			}
			fmt.Printf("Content type:   %s\n", res.ContentType)
			fmt.Printf("Content length: %s\n", length)
			if res.LastModified != "" {
				fmt.Printf("Last modified:  %s\n", res.LastModified)
			}
			if res.ETag != "" {
				fmt.Printf("ETag:           %s\n", res.ETag)
			}
		}
		fmt.Printf("Response time:  %d ms\n", res.ElapsedMs)
		switch t := res.TLS; {
		case t == nil:
			fmt.Println("Certificate:    none (not an HTTPS answer)")
		case t.Expired:
			fmt.Printf("Certificate expired on %s\n", t.ExpiredOn)
		case !t.Valid:
			fmt.Printf("Certificate:    NOT VALID: %s\n", t.VerifyError)
		default:
			fmt.Printf("Certificate:    valid until %s (%d day(s) left)\n", t.NotAfter, t.DaysRemaining)
		}
	}

	if badCert {
		if res.TLS.Expired {
			return defectf("Certificate expired on %s", res.TLS.ExpiredOn)
		}
		return defectf("certificate is not valid: %s", res.TLS.VerifyError)
	}
	return nil
}

func fetchExistsError(dst string) error {
	return exitClassf(14, "%q: %w (use --replace to overwrite it)", dst, fsx.ErrDestinationExists)
}

// classifyFetchError gives a download failure its exit class. A local file error
// keeps its own class.
func classifyFetchError(dst string, err error) error {
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	var urlErr *url.Error
	var opErr *net.OpError
	switch {
	case errors.Is(err, netdiag.ErrTooLarge):
		return exitClassf(10, "fetch get: %w (--max-bytes)", err)
	case errors.Is(err, fsx.ErrDestinationExists):
		return fetchExistsError(dst)
	case errors.As(err, &pathErr), errors.As(err, &linkErr):
		return fmt.Errorf("fetch get: %w", err)
	case errors.As(err, &urlErr), errors.As(err, &opErr),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, io.ErrUnexpectedEOF),
		strings.HasPrefix(err.Error(), "download "):
		return exitClassf(15, "fetch get: %w", err)
	}
	return fmt.Errorf("fetch get: %w", err)
}

func runFetchGet(o *fetchOpts, resume bool) error {
	switch info, err := os.Lstat(o.dst); {
	case err == nil && info.IsDir():
		return exitClassf(10, "destination %q is a folder; name the file to write", o.dst)
	case err == nil && !o.replace:
		return fetchExistsError(o.dst)
	}

	ctx := inspectContext()
	runStep("fetch get", "Downloading "+o.url)
	res, err := netdiag.FetchFile(ctx, o.url, o.dst, netdiag.FetchOptions{
		Resume:           resume,
		Replace:          o.replace,
		ExpectedChecksum: o.expected,
		HashAlgo:         o.algo,
		MaxBytes:         activeGuardrails().MaxBytes,
		Timeout:          o.timeout,
		MaxRedirects:     o.maxRedirects,
		Headers:          o.headers,
	})
	if err != nil {
		if inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}
		var mismatch *netdiag.ChecksumMismatchError
		if errors.As(err, &mismatch) {
			data := map[string]interface{}{
				"url":         res.URL,
				"finalUrl":    res.FinalURL,
				"destination": res.Destination,
				"algo":        mismatch.Algo,
				"expected":    mismatch.Expected,
				"checksum":    mismatch.Actual,
				"verified":    false,
			}
			if res.LastModified != "" {
				data["lastModified"] = res.LastModified
			}
			if res.ETag != "" {
				data["etag"] = res.ETag
			}
			runSetData(data)
			return defectf("%v; nothing was written to %q", mismatch, o.dst)
		}
		if st, serr := os.Stat(fsx.PartialName(o.dst)); serr == nil && st.Size() > 0 && strings.HasPrefix(err.Error(), "download in") {
			err = fmt.Errorf("%w; --resume goes on from there", err)
		}
		return classifyFetchError(o.dst, err)
	}

	runNumber("bytesWritten", res.BytesWritten)
	runNumber("elapsedMs", res.ElapsedMs)
	runSetData(fetchData(res))
	if !jsonOutputMode {
		verified := "not compared"
		if res.Verified {
			verified = "verified"
		}
		fmt.Printf("URL:       %s\n", res.URL)
		fmt.Printf("Final URL: %s\n", res.FinalURL)
		fmt.Printf("Saved to:  %s\n", res.Destination)
		fmt.Printf("Size:      %d bytes (%d ms)\n", res.BytesWritten, res.ElapsedMs)
		if res.Resumed {
			fmt.Printf("Resumed:   from byte %d\n", res.ResumedFrom)
		}
		if res.LastModified != "" {
			fmt.Printf("Modified:  %s\n", res.LastModified)
		}
		if res.ETag != "" {
			fmt.Printf("ETag:      %s\n", res.ETag)
		}
		fmt.Printf("%s:    %s (%s)\n", res.Algo, res.Checksum, verified)
	}
	return nil
}
