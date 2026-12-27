//go:build windows

package main

import (
	"bytes"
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
	"sync"
	"time"
	"unicode/utf8"

	"filedo/callstat"
	"filedo/fsx"
	"filedo/netdiag"
)

// Web check and verified download (FILEDO-1243, FILEDO-1613):
//
//	filedo fetch check (<url>.. | --items-from <file|->) [--concurrency <N>] [--method <HEAD|GET>] [--fingerprint <pin>] [--timeout <dur>] [--max-redirects <N>] [--no-follow] [--json] [nohist]
//	filedo fetch get <url> <dst> [--expect <hex>|--sha256 <hex>|--sha384 <hex>|--sha512 <hex>|--sha1 <hex>|--md5 <hex>|--crc32 <hex>]
//	    [--algo <name>] [--header "<Name>: <Value>"]... [--resume] [--replace] [--timeout <dur>] [--max-redirects <N>] [--max-bytes <size>] [--json] [nohist]
//
// --resume and --max-bytes are extracted by the dispatcher like on every verb.
//
// Exit codes:
//   - 0: check: the server(s) answered (valid TLS); get: the file is published
//   - 1: check: invalid/expired/mismatched TLS certificate (when no network error); get: checksum mismatch
//   - 10: usage error, or a download larger than --max-bytes
//   - 14: get: the destination exists and --replace was not given
//   - 15: network, DNS, HTTP or timeout failure (get: also TLS)
//   - 16: stopped by the caller

// fetchCheckURL is replaced by tests: netdiag trusts only the system store.
var fetchCheckURL = netdiag.CheckURL

const fetchUsage = "usage: filedo fetch check (<url>.. | --items-from <file|->) | filedo fetch get <url> <dst>"

type fetchOpts struct {
	sub          string // "check" or "get"
	url          string
	urls         []string
	itemsFrom    string
	concurrency  int
	dst          string
	method       string
	fingerprint  string
	noFollow     bool
	timeout      time.Duration
	maxRedirects int
	expected     string // "<algo>:<hex>" or bare hex
	algo         string
	replace      bool
	headers      http.Header
}

// fetchCheckItemResult is one ordered entry inside data.urls[] for multi-URL
// or --items-from fetch check runs.
type fetchCheckItemResult struct {
	URL           string                `json:"url"`
	FinalURL      string                `json:"finalUrl,omitempty"`
	Status        string                `json:"status"` // ok|tls-error|error
	HTTPStatus    int                   `json:"httpStatus"`
	StatusText    string                `json:"statusText,omitempty"`
	ContentType   string                `json:"contentType,omitempty"`
	ContentLength *int64                `json:"contentLength,omitempty"`
	LastModified  string                `json:"lastModified,omitempty"`
	ETag          string                `json:"etag,omitempty"`
	ElapsedMs     int64                 `json:"elapsedMs"`
	Healthy       bool                  `json:"healthy,omitempty"`
	Redirects     []netdiag.RedirectHop `json:"redirects,omitempty"`
	TLS           *netdiag.TLSInfo      `json:"tls,omitempty"`
	Error         string                `json:"error,omitempty"`
}

func validateFetchURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return exitClassf(10, "fetch needs an http:// or https:// address with a host")
	}
	if u.User != nil {
		return exitClassf(10, "the URL must not carry a user name or password")
	}
	return nil
}

func readURLItemsFile(path string) ([]string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, exitClassf(10, "%s needs a list file or -: %s <file|->", itemsFromFlag, itemsFromFlag)
	}
	var data []byte
	var label string
	if path == itemsFromStdin {
		label = "(standard input)"
		if jsonOutputMode && itemsStdin == os.Stdin && itemsStdinIsTerminal() {
			return nil, exitClassf(10, "%s - cannot read standard input from an interactive console in --json mode; pipe the list in or pass a list file", itemsFromFlag)
		}
		defer callstat.Start("stdin")()
		var buf bytes.Buffer
		chunk := make([]byte, 32*1024)
		for {
			if inspectStopped() {
				return nil, errRunStopped
			}
			n, rerr := itemsStdin.Read(chunk)
			if int64(buf.Len())+int64(n) > itemsFileMaxBytes {
				return nil, exitClassf(10, "the list on standard input is too large; a list holds at most %s", formatBytesInt64(itemsFileMaxBytes))
			}
			buf.Write(chunk[:n])
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return nil, fmt.Errorf("cannot read the list from standard input: %w", rerr)
			}
		}
		data = buf.Bytes()
	} else {
		label = path
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, exitClassf(11, "the list file %s was not found", path)
			}
			return nil, fmt.Errorf("cannot read the list file %s: %w", path, err)
		}
		if info.IsDir() {
			return nil, exitClassf(10, "%s names a folder, not a list file: %s", itemsFromFlag, path)
		}
		if info.Size() > itemsFileMaxBytes {
			return nil, exitClassf(10, "the list file %s is %s; a list file holds at most %s", path, formatBytesInt64(info.Size()), formatBytesInt64(itemsFileMaxBytes))
		}
		var rerr error
		data, rerr = os.ReadFile(path)
		if rerr != nil {
			return nil, fmt.Errorf("cannot read the list file %s: %w", path, rerr)
		}
	}
	return parseURLItemsList(label, data)
}

func parseURLItemsList(label string, data []byte) ([]string, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if len(data) >= 2 && ((data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF)) {
		return nil, exitClassf(10, "the list file %s is UTF-16; save it as UTF-8, one URL per line", label)
	}
	if !utf8.Valid(data) {
		return nil, exitClassf(10, "the list file %s is not UTF-8 text; save it as UTF-8, one URL per line", label)
	}
	var urls []string
	for n, line := range strings.Split(string(data), "\n") {
		item := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if len(item) >= 2 && item[0] == '"' && item[len(item)-1] == '"' {
			item = strings.TrimSpace(item[1 : len(item)-1])
		}
		if item == "" {
			continue
		}
		if strings.ContainsRune(item, 0) {
			return nil, exitClassf(10, "line %d of the list file %s holds a NUL character", n+1, label)
		}
		if len(urls) >= itemsFileMaxItems {
			return nil, exitClassf(10, "the list file %s holds more than %d items", label, itemsFileMaxItems)
		}
		if err := validateFetchURL(item); err != nil {
			return nil, exitClassf(10, "line %d of %s: %v", n+1, label, err)
		}
		urls = append(urls, item)
	}
	if len(urls) == 0 {
		return nil, exitClassf(10, "the list file %s holds no items (one URL per line)", label)
	}
	return urls, nil
}

func fetchTargetLabel(urls []string) string {
	if len(urls) == 0 {
		return ""
	}
	if len(urls) == 1 {
		return urls[0]
	}
	return fmt.Sprintf("%s (+%d)", urls[0], len(urls)-1)
}

var fetchHashLen = map[string]int{"sha256": 64, "sha384": 96, "sha512": 128, "sha1": 40, "md5": 32, "crc32": 8}

func parseFetchArgs(args []string) (*fetchOpts, error) {
	if len(args) == 0 {
		return nil, exitClassf(10, "fetch needs a sub-command; %s", fetchUsage)
	}
	o := &fetchOpts{
		sub:         strings.ToLower(args[0]),
		concurrency: netdiag.DefaultProbeConcurrency,
	}
	if o.sub != "check" && o.sub != "get" {
		return nil, exitClassf(10, "unknown fetch sub-command %q; %s", args[0], fetchUsage)
	}
	var positionals []string
	sums := 0
	fps := 0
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
		case key == "--fingerprint" && o.sub == "check":
			if v, err = value(); err == nil {
				fps++
				o.fingerprint = strings.TrimSpace(v)
			}
		case key == "--no-follow" && o.sub == "check" && !hasEq:
			o.noFollow = true
		case (key == "--concurrency" || key == "-concurrency" || key == "-c") && o.sub == "check":
			if v, err = value(); err == nil {
				n, nerr := strconv.Atoi(strings.TrimSpace(v))
				if nerr != nil || n < 1 || n > netdiag.MaxProbeConcurrency {
					err = exitClassf(10, "%s must be an integer between 1 and %d, got %q", key, netdiag.MaxProbeConcurrency, v)
				}
				o.concurrency = n
			}
		case (key == "--items-from" || key == "-items-from") && o.sub == "check":
			if o.itemsFrom != "" {
				err = exitClassf(10, "%s is given twice; put every URL into one list file", itemsFromFlag)
			} else if v, err = value(); err == nil {
				if strings.TrimSpace(v) == "" {
					err = exitClassf(10, "%s needs a list file or -: %s <file|->", itemsFromFlag, itemsFromFlag)
				} else {
					o.itemsFrom = v
				}
			}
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

	if o.sub == "check" {
		if o.itemsFrom != "" {
			if len(positionals) > 0 {
				return nil, exitClassf(10, "fetch check takes either URLs or %s, not both", itemsFromFlag)
			}
			urls, rerr := readURLItemsFile(o.itemsFrom)
			if rerr != nil {
				return nil, rerr
			}
			o.urls = urls
			o.url = urls[0]
		} else {
			if len(positionals) == 0 {
				return nil, exitClassf(10, "fetch check requires at least one URL or %s; %s", itemsFromFlag, fetchUsage)
			}
			for _, rawURL := range positionals {
				if verr := validateFetchURL(rawURL); verr != nil {
					return nil, verr
				}
			}
			o.urls = positionals
			o.url = positionals[0]
		}
		if fps > 1 {
			return nil, exitClassf(10, "give one expected fingerprint, not %d", fps)
		}
		if o.fingerprint != "" {
			if _, perr := netdiag.ParseCertFingerprint(o.fingerprint); perr != nil {
				return nil, exitClassf(10, "--fingerprint: %v", perr)
			}
		}
		return o, nil
	}

	if len(positionals) != 2 {
		return nil, exitClassf(10, "fetch get takes 2 argument(s), got %d; %s", len(positionals), fetchUsage)
	}
	o.url = positionals[0]
	if verr := validateFetchURL(o.url); verr != nil {
		return nil, verr
	}
	o.urls = []string{o.url}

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
	dst, err := fsx.Abs(raw)
	if err != nil {
		return nil, exitClassf(10, "cannot resolve destination %q: %v", raw, err)
	}
	o.dst = dst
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
		if failureExitCode(err) == 10 {
			usageFailure("fetch", full, "%v", err)
			return err
		}
		beginRun(runJudges, "fetch", "", full)
		reportRunError(err, hl)
		return err
	}
	verb := "fetch " + opts.sub
	kind := runActs
	if opts.sub == "check" {
		kind = runJudges
	}
	target := fetchTargetLabel(opts.urls)
	hl.SetCommand("fetch", target, opts.sub)
	beginRun(kind, verb, target, full)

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
		if len(opts.urls) > 1 || opts.itemsFrom != "" {
			return runFetchCheckMany(opts)
		}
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
		Method:              o.method,
		Timeout:             o.timeout,
		MaxRedirects:        o.maxRedirects,
		NoFollow:            o.noFollow,
		ExpectedFingerprint: o.fingerprint,
	})
	if err != nil && (inspectStopped() || ctx.Err() != nil) {
		return context.Canceled
	}
	badCert := res.TLS != nil && !res.TLS.Valid
	noTLSForPin := errors.Is(err, netdiag.ErrNoTLSForFingerprint)
	if err != nil && !badCert && !noTLSForPin {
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
		case t.FingerprintMatched != nil && *t.FingerprintMatched:
			fmt.Printf("Certificate:    pinned fingerprint matched; valid until %s (%d day(s) left)\n", t.NotAfter, t.DaysRemaining)
		default:
			fmt.Printf("Certificate:    valid until %s (%d day(s) left)\n", t.NotAfter, t.DaysRemaining)
		}
		if res.TLS != nil && res.TLS.Fingerprint != "" {
			fmt.Printf("Fingerprint:    %s (%s)\n", res.TLS.FingerprintPin, res.TLS.Fingerprint)
		}
	}

	if noTLSForPin {
		return defectf("expected certificate fingerprint, but %s did not answer over HTTPS", res.FinalURL)
	}
	if badCert {
		if res.TLS.FingerprintMatched != nil && !*res.TLS.FingerprintMatched {
			return defectf("certificate fingerprint mismatch: got %s (%s), expected %s", res.TLS.FingerprintPin, res.TLS.Fingerprint, res.TLS.ExpectedFingerprint)
		}
		if res.TLS.Expired {
			return defectf("Certificate expired on %s", res.TLS.ExpiredOn)
		}
		return defectf("certificate is not valid: %s", res.TLS.VerifyError)
	}
	return nil
}

func classifyFetchTLSDefect(res netdiag.WebCheckResult, noTLSForPin bool) string {
	if noTLSForPin {
		return fmt.Sprintf("expected certificate fingerprint, but %s did not answer over HTTPS", res.FinalURL)
	}
	if res.TLS != nil && res.TLS.FingerprintMatched != nil && !*res.TLS.FingerprintMatched {
		return fmt.Sprintf("certificate fingerprint mismatch: got %s (%s), expected %s", res.TLS.FingerprintPin, res.TLS.Fingerprint, res.TLS.ExpectedFingerprint)
	}
	if res.TLS != nil && res.TLS.Expired {
		return fmt.Sprintf("Certificate expired on %s", res.TLS.ExpiredOn)
	}
	if res.TLS != nil {
		return fmt.Sprintf("certificate is not valid: %s", res.TLS.VerifyError)
	}
	return "certificate is not valid"
}

func runFetchCheckMany(o *fetchOpts) error {
	ctx := inspectContext()
	concurrency := o.concurrency
	if concurrency <= 0 {
		concurrency = netdiag.DefaultProbeConcurrency
	}
	if concurrency > netdiag.MaxProbeConcurrency {
		concurrency = netdiag.MaxProbeConcurrency
	}
	if concurrency > len(o.urls) {
		concurrency = len(o.urls)
	}
	runStep("fetch check", fmt.Sprintf("Checking %d URL(s) (concurrency %d)", len(o.urls), concurrency))
	start := time.Now()
	results := make([]fetchCheckItemResult, len(o.urls))
	jobs := make(chan int, len(o.urls))
	for i := range o.urls {
		jobs <- i
	}
	close(jobs)

	checkOpts := netdiag.WebCheckOptions{
		Method:              o.method,
		Timeout:             o.timeout,
		MaxRedirects:        o.maxRedirects,
		NoFollow:            o.noFollow,
		ExpectedFingerprint: o.fingerprint,
	}

	var wg sync.WaitGroup
	wg.Add(concurrency)
	for range concurrency {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				rawURL := o.urls[idx]
				if err := ctx.Err(); err != nil {
					results[idx] = fetchCheckItemResult{
						URL:    rawURL,
						Status: "error",
						Error:  err.Error(),
					}
					continue
				}
				res, err := fetchCheckURL(ctx, rawURL, checkOpts)
				item := fetchCheckItemResult{
					URL:          rawURL,
					FinalURL:     res.FinalURL,
					HTTPStatus:   res.StatusCode,
					StatusText:   res.Status,
					ContentType:  res.ContentType,
					LastModified: res.LastModified,
					ETag:         res.ETag,
					ElapsedMs:    res.ElapsedMs,
					Healthy:      res.Healthy,
					Redirects:    res.Redirects,
					TLS:          res.TLS,
				}
				if res.StatusCode != 0 {
					cl := res.ContentLength
					item.ContentLength = &cl
				}
				badCert := res.TLS != nil && !res.TLS.Valid
				noTLSForPin := errors.Is(err, netdiag.ErrNoTLSForFingerprint)
				switch {
				case err != nil && !badCert && !noTLSForPin:
					item.Status = "error"
					item.Error = err.Error()
				case noTLSForPin || badCert:
					item.Status = "tls-error"
					item.Error = classifyFetchTLSDefect(res, noTLSForPin)
				default:
					item.Status = "ok"
				}
				results[idx] = item
			}
		}()
	}
	wg.Wait()
	elapsedMs := time.Since(start).Milliseconds()

	if inspectStopped() || ctx.Err() != nil {
		return context.Canceled
	}

	okCount := 0
	tlsFailedCount := 0
	netFailedCount := 0
	var badSummary []string
	for _, r := range results {
		switch r.Status {
		case "ok":
			okCount++
		case "tls-error":
			tlsFailedCount++
			badSummary = append(badSummary, fmt.Sprintf("%s (tls-error)", r.URL))
		default:
			netFailedCount++
			badSummary = append(badSummary, fmt.Sprintf("%s (%s)", r.URL, r.Status))
		}
	}
	failedCount := tlsFailedCount + netFailedCount

	runNumber("urlCount", len(results))
	runNumber("okCount", okCount)
	runNumber("failedCount", failedCount)
	runNumber("tlsFailedCount", tlsFailedCount)
	runNumber("elapsedMs", elapsedMs)
	runSetData(map[string]any{
		"urls":           results,
		"urlCount":       len(results),
		"okCount":        okCount,
		"failedCount":    failedCount,
		"tlsFailedCount": tlsFailedCount,
		"concurrency":    concurrency,
		"elapsedMs":      elapsedMs,
		"allOk":          failedCount == 0,
	})

	if !jsonOutputMode {
		for _, r := range results {
			if r.Error != "" {
				fmt.Printf("%-48s  %-9s  %3d  %d ms  %s\n", r.URL, r.Status, r.HTTPStatus, r.ElapsedMs, r.Error)
			} else {
				fmt.Printf("%-48s  %-9s  %3d  %d ms\n", r.URL, r.Status, r.HTTPStatus, r.ElapsedMs)
			}
		}
		fmt.Printf("Checked %d URL(s): %d ok, %d failed (%d TLS) (%d ms)\n", len(results), okCount, failedCount, tlsFailedCount, elapsedMs)
	}

	if netFailedCount > 0 {
		return exitClassf(15, "fetch check: %d of %d URL(s) failed: %s", failedCount, len(results), strings.Join(badSummary, ", "))
	}
	if tlsFailedCount > 0 {
		return defectf("%d of %d URL(s) failed TLS verification: %s", tlsFailedCount, len(results), strings.Join(badSummary, ", "))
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
	sha := res.Checksum
	if res.Algo != "sha256" {
		sum, _, herr := hashFileBufferedSHA256(ctx, o.dst)
		if herr != nil {
			return fmt.Errorf("fetch get: could not compute sha256 of %q: %w", o.dst, herr)
		}
		sha = hex.EncodeToString(sum[:])
	}
	data := fetchData(res)
	data["sha256"] = sha
	data["algorithm"] = "sha256"
	data["sizeBytes"] = res.BytesWritten
	runSetData(data)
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
