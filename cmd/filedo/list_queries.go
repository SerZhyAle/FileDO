//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"filedo/inspectrule"
)

// Query manifest for `filedo list --queries-from <manifest.json|->` (FILEDO-1734):
// runs several listings with their own roots and filters in one call. The whole
// manifest is validated before any listing runs; a runtime failure on one query
// is reported on that query while the remaining queries still answer.

const queriesFromFlag = "--queries-from"

// listQueriesStdin is swapped by tests to exercise `--queries-from -`.
var listQueriesStdin io.Reader = os.Stdin

type listQueriesManifest struct {
	Queries []json.RawMessage `json:"queries"`
}

type listQuerySpec struct {
	ID            string          `json:"id,omitempty"`
	Path          string          `json:"path,omitempty"`
	Paths         []string        `json:"paths,omitempty"`
	Name          queryStringList `json:"name,omitempty"`
	Newer         string          `json:"newer,omitempty"`
	Older         string          `json:"older,omitempty"`
	MinSize       querySizeSpec   `json:"minSize,omitempty"`
	MaxSize       querySizeSpec   `json:"maxSize,omitempty"`
	Sort          string          `json:"sort,omitempty"`
	Asc           *bool           `json:"asc,omitempty"`
	Desc          *bool           `json:"desc,omitempty"`
	Limit         *int            `json:"limit,omitempty"`
	Depth         *int            `json:"depth,omitempty"`
	Type          string          `json:"type,omitempty"`
	Dirs          *bool           `json:"dirs,omitempty"`
	ExcludeDir    queryStringList `json:"excludeDir,omitempty"`
	ExcludeFile   queryStringList `json:"excludeFile,omitempty"`
	KeepDir       queryStringList `json:"keepDir,omitempty"`
	ExcludePath   queryStringList `json:"excludePath,omitempty"`
	Links         *bool           `json:"links,omitempty"`
	ExcludeHidden *bool           `json:"excludeHidden,omitempty"`
	Gitignore     *bool           `json:"gitignore,omitempty"`
	FullWalk      *bool           `json:"fullWalk,omitempty"`
	SummaryOnly   *bool           `json:"summaryOnly,omitempty"`
	Fingerprint   *bool           `json:"fingerprint,omitempty"`
	Hash          queryHashSpec   `json:"hash,omitempty"`
}

type queryStringList []string

func (l *queryStringList) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return errors.New("must be a string or an array of strings")
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*l = queryStringList{s}
		return nil
	}
	if b[0] == '[' {
		var raw []json.RawMessage
		if err := json.Unmarshal(b, &raw); err != nil {
			return err
		}
		out := make(queryStringList, len(raw))
		for i, item := range raw {
			t := bytes.TrimSpace(item)
			if len(t) == 0 || t[0] != '"' {
				return fmt.Errorf("element %d must be a string", i)
			}
			if err := json.Unmarshal(t, &out[i]); err != nil {
				return err
			}
		}
		*l = out
		return nil
	}
	return errors.New("must be a string or an array of strings")
}

type querySizeSpec string

func (s *querySizeSpec) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return errors.New("must be a byte size string or non-negative integer")
	}
	if b[0] == '"' {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		if strings.TrimSpace(str) == "" {
			return errors.New("byte size string cannot be empty")
		}
		*s = querySizeSpec(str)
		return nil
	}
	var n int64
	if err := json.Unmarshal(b, &n); err != nil || n < 0 {
		return errors.New("must be a byte size string or non-negative integer")
	}
	*s = querySizeSpec(strconv.FormatInt(n, 10))
	return nil
}

type queryHashSpec struct {
	set  bool
	on   bool
	algo string
}

func (h *queryHashSpec) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return errors.New("must be true, false, or a hash algorithm name")
	}
	if bytes.Equal(b, []byte("true")) {
		*h = queryHashSpec{set: true, on: true}
		return nil
	}
	if bytes.Equal(b, []byte("false")) {
		*h = queryHashSpec{set: true, on: false}
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return errors.New("hash algorithm name cannot be empty")
		}
		*h = queryHashSpec{set: true, on: true, algo: s}
		return nil
	}
	return errors.New("must be true, false, or a hash algorithm name")
}

type preparedListQuery struct {
	index int
	id    string
	label string
	opts  *listOpts
}

func queriesFromRequested(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if isQueriesFromToken(a) {
			return true
		}
	}
	return false
}

func isQueriesFromToken(a string) bool {
	low := strings.ToLower(a)
	return low == queriesFromFlag ||
		low == "-queries-from" ||
		strings.HasPrefix(low, queriesFromFlag+"=") ||
		strings.HasPrefix(low, "-queries-from=")
}

func parseListQueriesArgs(rest []string, now time.Time) (manifest string, baseArgs []string, err error) {
	seen := false
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if tok == "--" {
			return "", nil, exitClassf(10, "list %s takes its paths from the manifest only", queriesFromFlag)
		}
		if isItemsFromToken(tok) {
			return "", nil, exitClassf(10, "%s and %s exclude each other", queriesFromFlag, itemsFromFlag)
		}
		if isQueriesFromToken(tok) {
			if seen {
				return "", nil, exitClassf(10, "%s is given twice; put every query into one manifest", queriesFromFlag)
			}
			seen = true
			if eq := strings.IndexByte(tok, '='); eq >= 0 {
				manifest = tok[eq+1:]
			} else {
				if i+1 >= len(rest) || rest[i+1] == "--" || isQueriesFromToken(rest[i+1]) {
					return "", nil, exitClassf(10, "%s needs a manifest: %s <manifest.json|->", queriesFromFlag, queriesFromFlag)
				}
				i++
				manifest = rest[i]
			}
			if strings.TrimSpace(manifest) == "" {
				return "", nil, exitClassf(10, "%s needs a manifest: %s <manifest.json|->", queriesFromFlag, queriesFromFlag)
			}
			continue
		}
		baseArgs = append(baseArgs, tok)
	}
	if !seen {
		return "", nil, exitClassf(10, "%s needs a manifest: %s <manifest.json|->", queriesFromFlag, queriesFromFlag)
	}
	if len(baseArgs) > 0 {
		probe, perr := parseListArgs(append(slices.Clone(baseArgs), "."), now)
		if perr != nil {
			return "", nil, perr
		}
		if probe.targets != nil {
			return "", nil, exitClassf(10, "list %s takes its paths from the manifest only", queriesFromFlag)
		}
	}
	return manifest, baseArgs, nil
}

func readListQueriesManifest(path string) ([]listQuerySpec, error) {
	var data []byte
	if path == "-" {
		b, err := io.ReadAll(io.LimitReader(listQueriesStdin, itemsFileMaxBytes+1))
		if err != nil {
			return nil, fmt.Errorf("cannot read the manifest from standard input: %w", err)
		}
		data = b
	} else {
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, exitClassf(11, "the manifest %s was not found", path)
			}
			return nil, fmt.Errorf("cannot read the manifest %s: %w", path, err)
		}
		if info.IsDir() {
			return nil, exitClassf(10, "%s names a folder, not a manifest: %s", queriesFromFlag, path)
		}
		if info.Size() > itemsFileMaxBytes {
			return nil, exitClassf(10, "the manifest %s is %s; a manifest holds at most %s", path, formatBytesInt64(info.Size()), formatBytesInt64(itemsFileMaxBytes))
		}
		data, err = os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("cannot read the manifest %s: %w", path, err)
		}
	}
	return parseListQueriesManifest(data)
}

func parseListQueriesManifest(data []byte) ([]listQuerySpec, error) {
	if int64(len(data)) > itemsFileMaxBytes {
		return nil, exitClassf(10, "the manifest is larger than %s", formatBytesInt64(itemsFileMaxBytes))
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if len(data) >= 2 && ((data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF)) {
		return nil, exitClassf(10, "the manifest is UTF-16; save it as UTF-8 JSON")
	}
	if !utf8.Valid(data) {
		return nil, exitClassf(10, "the manifest is not UTF-8 text; save it as UTF-8 JSON")
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, exitClassf(10, "the manifest holds a NUL byte")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, exitClassf(10, `the manifest is empty (expected {"queries":[...]})`)
	}

	var env listQueriesManifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		return nil, exitClassf(10, `the manifest is not valid JSON of the form {"queries":[...]}: %v`, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, exitClassf(10, "the manifest has extra data after its closing brace")
	}
	if len(env.Queries) == 0 {
		return nil, exitClassf(10, `the manifest holds no queries (expected {"queries":[...]})`)
	}
	if len(env.Queries) > itemsFileMaxItems {
		return nil, exitClassf(10, "the manifest holds more than %d queries", itemsFileMaxItems)
	}

	specs := make([]listQuerySpec, len(env.Queries))
	seenIDs := make(map[string]int, len(env.Queries))
	for i, raw := range env.Queries {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return nil, exitClassf(10, "query %d must be a JSON object", i+1)
		}
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &keys); err != nil {
			return nil, exitClassf(10, "query %d is not a valid JSON object: %v", i+1, err)
		}
		for k, v := range keys {
			if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
				return nil, exitClassf(10, "query %d: key %q cannot be null", i+1, k)
			}
		}
		var q listQuerySpec
		qdec := json.NewDecoder(bytes.NewReader(trimmed))
		qdec.DisallowUnknownFields()
		if err := qdec.Decode(&q); err != nil {
			return nil, exitClassf(10, "query %d: %v", i+1, err)
		}
		if _, err := qdec.Token(); !errors.Is(err, io.EOF) {
			return nil, exitClassf(10, "query %d has extra data after its closing brace", i+1)
		}
		if strings.ContainsRune(q.ID, 0) {
			return nil, exitClassf(10, "query %d: id holds a NUL character", i+1)
		}
		if q.ID != "" {
			key := strings.ToLower(q.ID)
			if prev, dup := seenIDs[key]; dup {
				return nil, exitClassf(10, "query %d repeats id %q (already used by query %d)", i+1, q.ID, prev)
			}
			seenIDs[key] = i + 1
		}
		_, hasPath := keys["path"]
		_, hasPaths := keys["paths"]
		if hasPath && hasPaths {
			return nil, exitClassf(10, `query %d takes "path" or "paths", not both`, i+1)
		}
		if !hasPath && !hasPaths {
			return nil, exitClassf(10, `query %d needs "path" or "paths"`, i+1)
		}
		if hasPath {
			if strings.TrimSpace(q.Path) == "" || strings.ContainsRune(q.Path, 0) {
				return nil, exitClassf(10, `query %d: "path" must be a non-empty path without NUL`, i+1)
			}
		} else {
			if len(q.Paths) == 0 {
				return nil, exitClassf(10, `query %d: "paths" must list at least one path`, i+1)
			}
			for j, p := range q.Paths {
				if strings.TrimSpace(p) == "" || strings.ContainsRune(p, 0) {
					return nil, exitClassf(10, `query %d: paths[%d] must be a non-empty path without NUL`, i+1, j)
				}
			}
		}
		specs[i] = q
	}
	return specs, nil
}

func buildPreparedListQueries(baseArgs []string, specs []listQuerySpec, now time.Time) ([]preparedListQuery, error) {
	prepared := make([]preparedListQuery, len(specs))
	for i, q := range specs {
		qArgs := make([]string, 0, len(baseArgs)+16)
		qArgs = append(qArgs, baseArgs...)
		for _, v := range q.Name {
			qArgs = append(qArgs, "--name", v)
		}
		if q.Newer != "" {
			qArgs = append(qArgs, "--newer", q.Newer)
		}
		if q.Older != "" {
			qArgs = append(qArgs, "--older", q.Older)
		}
		if q.MinSize != "" {
			qArgs = append(qArgs, "--min-size", string(q.MinSize))
		}
		if q.MaxSize != "" {
			qArgs = append(qArgs, "--max-size", string(q.MaxSize))
		}
		if q.Sort != "" {
			qArgs = append(qArgs, "--sort", q.Sort)
		}
		if q.Asc != nil && *q.Asc {
			qArgs = append(qArgs, "--asc")
		}
		if q.Desc != nil && *q.Desc {
			qArgs = append(qArgs, "--desc")
		}
		if q.Limit != nil {
			qArgs = append(qArgs, "--limit", strconv.Itoa(*q.Limit))
		}
		if q.Depth != nil {
			qArgs = append(qArgs, "--depth", strconv.Itoa(*q.Depth))
		}
		if q.Type != "" {
			qArgs = append(qArgs, "--type", q.Type)
		}
		if q.Dirs != nil && *q.Dirs {
			qArgs = append(qArgs, "--dirs")
		}
		for _, v := range q.ExcludeDir {
			qArgs = append(qArgs, "--exclude-dir", v)
		}
		for _, v := range q.ExcludeFile {
			qArgs = append(qArgs, "--exclude-file", v)
		}
		for _, v := range q.KeepDir {
			qArgs = append(qArgs, "--keep-dir", v)
		}
		for _, v := range q.ExcludePath {
			qArgs = append(qArgs, "--exclude-path", v)
		}
		if q.Links != nil && *q.Links {
			qArgs = append(qArgs, "--links")
		}
		if q.ExcludeHidden != nil && *q.ExcludeHidden {
			qArgs = append(qArgs, "--exclude-hidden")
		}
		if q.Gitignore != nil && *q.Gitignore {
			qArgs = append(qArgs, "--gitignore")
		}
		if q.FullWalk != nil && *q.FullWalk {
			qArgs = append(qArgs, "--full-walk")
		}
		if q.SummaryOnly != nil && *q.SummaryOnly {
			qArgs = append(qArgs, "--summary-only")
		}
		if q.Fingerprint != nil && *q.Fingerprint {
			qArgs = append(qArgs, "--fingerprint")
		}
		if q.Hash.set && q.Hash.on {
			if q.Hash.algo == "" {
				qArgs = append(qArgs, "--hash")
			} else {
				qArgs = append(qArgs, "--hash="+q.Hash.algo)
			}
		}
		qArgs = append(qArgs, "--")
		if q.Path != "" {
			qArgs = append(qArgs, q.Path)
		} else {
			qArgs = append(qArgs, q.Paths...)
		}

		o, err := parseListArgs(qArgs, now)
		if err != nil {
			return nil, exitClassf(failureExitCode(err), "query %d: %v", i+1, err)
		}
		if q.SummaryOnly != nil && !*q.SummaryOnly {
			o.summaryOnly = false
		}
		if q.Fingerprint != nil && !*q.Fingerprint {
			o.fingerprint = false
		}
		if q.Links != nil && !*q.Links {
			o.links = false
		}
		if q.ExcludeHidden != nil && !*q.ExcludeHidden {
			o.noHidden = false
		}
		if q.Gitignore != nil && !*q.Gitignore {
			o.gitignore = false
		}
		if q.FullWalk != nil && !*q.FullWalk {
			o.fullWalk = false
		}
		if q.Hash.set && !q.Hash.on {
			o.hashAlgo = ""
		}
		if q.Asc != nil && !*q.Asc && q.Desc != nil && *q.Desc {
			o.desc = true
		}
		if q.Desc != nil && !*q.Desc && q.Asc != nil && *q.Asc {
			o.desc = false
		}
		if o.hashAlgo != "" && o.summaryOnly && !o.fingerprint {
			return nil, exitClassf(10, "query %d: --hash puts a checksum on each file row; it cannot be combined with --summary-only", i+1)
		}
		if len(q.Paths) > 0 && o.targets == nil {
			o.targets = []string{o.target}
		}
		label := q.ID
		if label == "" {
			if q.Path != "" {
				label = q.Path
			} else {
				label = fmt.Sprintf("query %d", i+1)
			}
		}
		prepared[i] = preparedListQuery{
			index: i + 1,
			id:    q.ID,
			label: label,
			opts:  o,
		}
	}
	return prepared, nil
}

func runListQueries(rest, args []string, hl *HistoryLogger) error {
	now := inspectNow()
	manifestPath, baseArgs, parseErr := parseListQueriesArgs(rest, now)
	hl.SetCommand("list", manifestPath, "list")
	beginRun(runActs, "list", manifestPath, args)
	if aErr := refuseAtomicOnReadOnly("list", "listing directory contents is read-only"); aErr != nil {
		return aErr
	}
	if isDryRun() {
		return refuseDryRunOnReadOnly("list", "listing files is read-only")
	}
	if perr := refusePlanOutUnsupported("list"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("list")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if parseErr != nil {
		return parseErr
	}
	specs, err := readListQueriesManifest(manifestPath)
	if err != nil {
		return err
	}
	prepared, err := buildPreparedListQueries(baseArgs, specs, now)
	if err != nil {
		return err
	}

	results := make([]map[string]interface{}, 0, len(prepared))
	var (
		allCauses         causeKeeper
		okCount, failed   int
		totalMatched      int64
		totalBytes        int64
		totalShown        int64
		totalScanned      int64
		totalFolders      int64
		totalUnreadable   int64
		totalSkippedLinks int64
		hasSkippedLinks   = true
		anyHash           bool
		totalHashedFiles  int64
		totalHashedBytes  int64
	)

	for _, pq := range prepared {
		if inspectStopped() {
			fmt.Println("Stopped before completion.")
			return nil
		}
		runStep("query", fmt.Sprintf("Query %d of %d: %s", pq.index, len(prepared), pq.label))

		qData := map[string]interface{}{"queryIndex": pq.index}
		if pq.id != "" {
			qData["id"] = pq.id
		}
		var (
			res        *listResult
			baseDir    string
			fpRoots    []string
			qStatus    string
			qErr       error
			qTarget    string
			qIsSummary bool
		)
		if pq.opts.targets != nil {
			qTarget = fmt.Sprintf("%d folder(s)", len(pq.opts.targets))
			var rootData []map[string]interface{}
			var stopped bool
			res, rootData, fpRoots, stopped = gatherListMany(pq.opts)
			if stopped {
				fmt.Println("Stopped before completion.")
				return nil
			}
			qData["roots"] = rootData
		} else {
			qTarget = pq.opts.target
			absRoot, nerr := normalizeInspectTarget(pq.opts.target)
			if nerr != nil {
				qStatus, qErr = "unreadable", nerr
			} else {
				qTarget = absRoot
				info, serr := inspectStat(absRoot)
				switch {
				case errors.Is(serr, os.ErrNotExist):
					qStatus, qErr = "missing", preRunError(serr)
				case serr != nil:
					qStatus, qErr = "unreadable", preRunError(serr)
				case !info.IsDir():
					r, parent, ferr := gatherListSingleFile(pq.opts, absRoot, info)
					if ferr != nil {
						qStatus, qErr = "refused", ferr
					} else {
						res, baseDir, fpRoots = r, parent, []string{parent}
						qData["root"] = parent
						setAnsweredBy(qData, res.index)
					}
				default:
					r, gerr := gatherListQuickest(pq.opts, absRoot)
					if errors.Is(gerr, errRunStopped) {
						fmt.Println("Stopped before completion.")
						return nil
					}
					res, baseDir, fpRoots = r, absRoot, []string{absRoot}
					qData["root"] = absRoot
					setAnsweredBy(qData, res.index)
				}
			}
		}

		if res == nil {
			failed++
			hasSkippedLinks = false
			qExit := failureExitCode(qErr)
			reason := qErr.Error()
			reasonCode := errorReasonToken(qErr)
			unr := []unreadableEntry{{Path: qTarget, Reason: reason, ReasonCode: reasonCode}}
			runItemWithReasonCode(qStatus, pq.label, reason, reasonCode)
			allCauses.keep(qErr)
			qData["status"] = qStatus
			qData["exitCode"] = qExit
			qData["reason"] = reason
			if reasonCode != "" {
				qData["reasonCode"] = reasonCode
			}
			qData["root"] = qTarget
			qData["incomplete"] = true
			qData["rootUnreadable"] = true
			qData["unreadable"] = unr
			qData["matchedFiles"] = int64(0)
			qData["matchedBytes"] = int64(0)
			qData["shownFiles"] = 0
			qData["scannedFiles"] = int64(0)
			qData["scannedFolders"] = int64(0)
			qData["unreadableEntries"] = 1
			qData["truncated"] = false
			totalUnreadable++
			if !jsonOutputMode {
				fmt.Printf("\nQuery %s:\n  Failed (%s): %s\n", pq.label, qStatus, reason)
			}
			results = append(results, qData)
			continue
		}

		if pq.opts.hashAlgo != "" {
			anyHash = true
			if err := hashListRows(pq.opts, baseDir, res); err != nil {
				return listHashStopped(res)
			}
		}
		var qCauses causeKeeper
		for _, u := range res.unreadable {
			allCauses.keep(u.err)
		}
		unreadable := reportUnreadable(res.unreadable, &qCauses)
		sort.Slice(res.shown, func(i, j int) bool {
			return inspectrule.Less(res.shown[i], res.shown[j], pq.opts.sortBy, pq.opts.desc)
		})
		if pq.opts.fingerprint && len(unreadable) == 0 {
			applyListFingerprint(pq.opts, baseDir, fpRoots, res)
		}
		if pq.opts.fingerprint && pq.opts.limit > 0 && len(res.shown) > pq.opts.limit {
			res.shown = res.shown[:pq.opts.limit]
		}
		qNumbers, qTrunc := listAnswer(pq.opts, res, unreadable, qData)
		for k, v := range qNumbers {
			qData[k] = v
		}

		totalMatched += res.matchedCount
		totalBytes += res.matchedBytes
		qIsSummary = pq.opts.summaryOnly
		if !qIsSummary {
			totalShown += int64(len(res.shown))
		}
		totalScanned += res.scannedFiles
		totalFolders += res.scannedFolders
		totalUnreadable += int64(len(unreadable))
		if res.skippedLinks == nil {
			hasSkippedLinks = false
		} else if hasSkippedLinks {
			totalSkippedLinks += *res.skippedLinks
		}
		if pq.opts.hashAlgo != "" {
			totalHashedFiles += res.hashedFiles
			totalHashedBytes += res.hashedBytes
		}

		if len(unreadable) > 0 {
			failed++
			msg := fmt.Sprintf("%d folder(s) or entry(ies) could not be opened", len(unreadable))
			qClassified := qCauses.classify(errors.New(msg))
			qExit := failureExitCode(qClassified)
			qData["status"] = "incomplete"
			qData["exitCode"] = qExit
			qData["reason"] = msg
			if code := errorReasonToken(qCauses.get()); code != "" {
				qData["reasonCode"] = code
			}
		} else {
			okCount++
			qData["status"] = "listed"
			qData["exitCode"] = 0
		}

		if !jsonOutputMode {
			fmt.Printf("\nQuery %s:\n", pq.label)
			if qIsSummary {
				bare := *res
				bare.shown = nil
				printList(qTarget, &bare, unreadable, qTrunc)
			} else {
				printList(qTarget, res, unreadable, qTrunc)
			}
		}
		results = append(results, qData)
	}

	runNumber("queries", len(prepared))
	runNumber("queriesOk", okCount)
	runNumber("queriesFailed", failed)
	runNumber("matchedFiles", totalMatched)
	runNumber("matchedBytes", totalBytes)
	runNumber("shownFiles", totalShown)
	runNumber("scannedFiles", totalScanned)
	runNumber("scannedFolders", totalFolders)
	runNumber("unreadableEntries", totalUnreadable)
	if hasSkippedLinks {
		runNumber("skippedLinks", totalSkippedLinks)
	}
	if anyHash {
		runNumber("hashedFiles", totalHashedFiles)
		runNumber("hashedBytes", totalHashedBytes)
	}
	runSetData(map[string]interface{}{
		"manifest":   manifestPath,
		"incomplete": failed > 0,
		"queries":    results,
	})
	summary := fmt.Sprintf("Queries: %d total, %d ok, %d failed", len(prepared), okCount, failed)
	if !jsonOutputMode {
		fmt.Printf("\n%s\n", summary)
	}
	runSummary(summary)
	if failed > 0 {
		return allCauses.classify(fmt.Errorf("list --queries-from incomplete: %d of %d query(ies) failed", failed, len(prepared)))
	}
	return nil
}
