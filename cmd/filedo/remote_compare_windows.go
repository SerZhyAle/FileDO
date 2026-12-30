//go:build windows

package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"filedo/fsx"
)

// Cross-computer compare engine (FILEDO-1809).
//
// Compares two files or two folder trees across:
//   - local <-> configured Windows SSH remote computer (both directions)
//   - remoteA <-> remoteB (two different configured Windows SSH remote computers)
//   - same remote computer (delegates directly to that host's remote `compare` tool)
//   - local <-> local (reuses the same local probe/scan/hash helpers)
//
// File content is never copied across the wire: metadata comes from local
// os.Stat/scanFiles and remote `file_info`/`list`, and when byHash is set,
// SHA-256 digests are computed independently on each host (batched `checksum`
// calls for same-size folder pairs only).

const (
	crossHostLocalName         = "local"
	remoteCompareHashBatchSize = 64
	compareDiffersReason       = "compare-differs"
)

type crossHostCompareRequest struct {
	FromHost   string
	ToHost     string
	Source     string
	Target     string
	ByHash     bool
	Strict     bool
	SyncPlan   bool
	DeleteMode string
	ExtraArgs  []string
}

type crossHostCompareDiff struct {
	RelPath string `json:"relPath"`
	SrcSize int64  `json:"srcSize"`
	DstSize int64  `json:"dstSize"`
}

type crossHostCompareFile struct {
	RelPath   string `json:"relPath"`
	SizeBytes int64  `json:"sizeBytes"`
	ModTime   string `json:"modTime,omitempty"`
}

type crossHostEndpoint struct {
	raw     string
	name    string
	isLocal bool
	host    remoteHost
}

type compareEndpointProbe struct {
	isDir bool
	size  int64
	mod   time.Time
	hash  string // optional SHA-256 if already returned by file_info
}

type remoteListAnswer struct {
	ExitCode int    `json:"exitCode"`
	Reason   string `json:"reason"`
	Message  string `json:"message"`
	Data     struct {
		HasFiles       bool
		Files          []remoteListFileRow
		Unreadable     []remoteUnreadableRow
		RootUnreadable bool
		Incomplete     bool
		Truncated      bool
	}
}

type remoteListFileRow struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"sizeBytes"`
	ModTime   string `json:"modTime"`
	Link      string `json:"link"`
}

type remoteUnreadableRow struct {
	Path       string `json:"path"`
	Reason     string `json:"reason"`
	ReasonCode string `json:"reasonCode"`
}

// runCrossHostCompare compares two files or folder trees across local and/or
// configured Windows SSH remote hosts without transferring file content.
// It never mutates global currentRun state and always returns a populated
// machineAnswer alongside any typed error matching ans.ExitCode.
func runCrossHostCompare(ctx context.Context, pool *remoteMCPPool, req crossHostCompareRequest) (machineAnswer, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()

	from, to, hostLabel, err := resolveCrossHostCompareEndpoints(pool, req.FromHost, req.ToHost)
	if err != nil {
		return buildCrossHostErrorAnswer(hostLabel, req, started, err), err
	}

	if err := validateCrossHostCompareRequest(req); err != nil {
		return buildCrossHostErrorAnswer(hostLabel, req, started, err), err
	}

	// Same remote computer: delegate directly to its remote `compare` tool.
	if !from.isLocal && !to.isLocal && strings.EqualFold(from.host.Name, to.host.Name) {
		return runSameRemoteCompare(ctx, pool, from.host, req, started)
	}

	// Probe both sides in parallel to verify accessibility and detect file vs folder.
	var (
		srcProbe, dstProbe compareEndpointProbe
		srcErr, dstErr     error
		wg                 sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		srcProbe, srcErr = probeCrossHostEndpoint(ctx, pool, from, req.Source, "source")
	}()
	go func() {
		defer wg.Done()
		dstProbe, dstErr = probeCrossHostEndpoint(ctx, pool, to, req.Target, "target")
	}()
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return buildCrossHostStoppedAnswer(hostLabel, from.name, to.name, req, started), errRunStopped
	}
	if srcErr != nil {
		return buildCrossHostErrorAnswer(hostLabel, req, started, srcErr), srcErr
	}
	if dstErr != nil {
		return buildCrossHostErrorAnswer(hostLabel, req, started, dstErr), dstErr
	}
	if srcProbe.isDir != dstProbe.isDir {
		srcKind, dstKind := "file", "file"
		if srcProbe.isDir {
			srcKind = "folder"
		}
		if dstProbe.isDir {
			dstKind = "folder"
		}
		err := &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err: fmt.Errorf(
				"cannot compare a %s with a %s (source %q on %s is a %s, target %q on %s is a %s)",
				srcKind, dstKind, req.Source, from.name, srcKind, req.Target, to.name, dstKind,
			),
		}
		return buildCrossHostErrorAnswer(hostLabel, req, started, err), err
	}

	if !srcProbe.isDir {
		return runCrossHostCompareFiles(ctx, pool, from, to, hostLabel, req, srcProbe, dstProbe, started)
	}

	if from.isLocal && to.isLocal {
		overlap, oerr := pathsOverlap(filepath.Clean(req.Source), filepath.Clean(req.Target))
		if oerr != nil {
			err := exitClassf(2, "compare: cannot resolve %q and %q: %v", req.Source, req.Target, oerr)
			return buildCrossHostErrorAnswer(hostLabel, req, started, err), err
		}
		if overlap {
			err := overlapError("compare", req.Source, req.Target)
			return buildCrossHostErrorAnswer(hostLabel, req, started, err), err
		}
	}

	return runCrossHostCompareFolders(ctx, pool, from, to, hostLabel, req, started)
}

func resolveCrossHostCompareEndpoints(pool *remoteMCPPool, rawFrom, rawTo string) (crossHostEndpoint, crossHostEndpoint, string, error) {
	from, err := resolveCrossHostCompareOne(pool, rawFrom)
	if err != nil {
		return crossHostEndpoint{}, crossHostEndpoint{}, crossHostLabelFor(rawFrom, rawTo), err
	}
	to, err := resolveCrossHostCompareOne(pool, rawTo)
	if err != nil {
		return crossHostEndpoint{}, crossHostEndpoint{}, crossHostLabelFor(from.name, rawTo), err
	}
	return from, to, crossHostLabel(from, to), nil
}

func resolveCrossHostCompareOne(pool *remoteMCPPool, raw string) (crossHostEndpoint, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, crossHostLocalName) {
		return crossHostEndpoint{raw: raw, name: crossHostLocalName, isLocal: true}, nil
	}
	if isADBHostSelector(trimmed) {
		return crossHostEndpoint{}, androidCrossHostCompareRefusal(trimmed)
	}
	if pool == nil {
		return crossHostEndpoint{}, exitClassf(2, "remote host pool is not configured for remote computer %q", trimmed)
	}
	host, err := pool.lookupHost(trimmed)
	if err != nil {
		return crossHostEndpoint{}, remoteMCPErrorToCLI(trimmed, err)
	}
	if strings.EqualFold(host.Kind, remoteHostKindAndroid) {
		return crossHostEndpoint{}, androidCrossHostCompareRefusal(host.Name)
	}
	return crossHostEndpoint{
		raw:     raw,
		name:    host.Name,
		isLocal: false,
		host:    host,
	}, nil
}

func androidCrossHostCompareRefusal(name string) error {
	return &jsonRefusalError{
		code:   10,
		reason: reasonBadArgument,
		err: fmt.Errorf(
			"cross-computer compare supports configured Windows SSH computers and local only; Android device %q is not supported. Use --host %s for single-host Android reads.",
			name, name,
		),
	}
}

func crossHostLabel(from, to crossHostEndpoint) string {
	switch {
	case from.isLocal && to.isLocal:
		return ""
	case from.isLocal:
		return to.name
	case to.isLocal:
		return from.name
	case strings.EqualFold(from.name, to.name):
		return from.name
	default:
		return from.name + "->" + to.name
	}
}

func crossHostLabelFor(rawFrom, rawTo string) string {
	f := strings.TrimSpace(rawFrom)
	t := strings.TrimSpace(rawTo)
	if f == "" {
		f = crossHostLocalName
	}
	if t == "" {
		t = crossHostLocalName
	}
	if strings.EqualFold(f, crossHostLocalName) && strings.EqualFold(t, crossHostLocalName) {
		return ""
	}
	if strings.EqualFold(f, crossHostLocalName) {
		return t
	}
	if strings.EqualFold(t, crossHostLocalName) {
		return f
	}
	if strings.EqualFold(f, t) {
		return f
	}
	return f + "->" + t
}

func validateCrossHostCompareRequest(req crossHostCompareRequest) error {
	if strings.TrimSpace(req.Source) == "" {
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: errors.New("compare requires a source path")}
	}
	if strings.TrimSpace(req.Target) == "" {
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: errors.New("compare requires a target path")}
	}
	if req.SyncPlan || syncPlanRequested(req.ExtraArgs) {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    errors.New("cross-computer compare does not support --sync-plan; remove --sync-plan to run a read-only comparison"),
		}
	}
	if strings.TrimSpace(req.DeleteMode) != "" {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("cross-computer compare does not support delete mode %q; remove delete/del to run a read-only comparison", req.DeleteMode),
		}
	}
	if len(req.ExtraArgs) > 0 {
		opts, rest := splitCompareArgs(req.ExtraArgs)
		if opts.allowMismatch || opts.assumeYes || opts.permanent {
			return &jsonRefusalError{
				code:   10,
				reason: reasonBadArgument,
				err:    errors.New("cross-computer compare does not support mutating delete options (--allow-mismatch, --yes, --permanent)"),
			}
		}
		if len(rest) > 0 {
			op := strings.ToLower(rest[0])
			if op == "delete" || op == "del" {
				return &jsonRefusalError{
					code:   10,
					reason: reasonBadArgument,
					err:    errors.New("cross-computer compare does not support delete/del; run compare without mutating sub-operations"),
				}
			}
			return &jsonRefusalError{
				code:   10,
				reason: reasonBadArgument,
				err:    fmt.Errorf("unsupported option %q for cross-computer compare", rest[0]),
			}
		}
	}
	return nil
}

func runSameRemoteCompare(ctx context.Context, pool *remoteMCPPool, host remoteHost, req crossHostCompareRequest, started time.Time) (machineAnswer, error) {
	toolArgs := map[string]json.RawMessage{}
	if err := remoteSetJSON(toolArgs, "source", req.Source); err != nil {
		return buildCrossHostErrorAnswer(host.Name, req, started, err), err
	}
	if err := remoteSetJSON(toolArgs, "destination", req.Target); err != nil {
		return buildCrossHostErrorAnswer(host.Name, req, started, err), err
	}
	if req.ByHash {
		if err := remoteSetJSON(toolArgs, "by-hash", true); err != nil {
			return buildCrossHostErrorAnswer(host.Name, req, started, err), err
		}
	}
	if req.Strict {
		if err := remoteSetJSON(toolArgs, "strict", true); err != nil {
			return buildCrossHostErrorAnswer(host.Name, req, started, err), err
		}
	}

	res, err := pool.callTool(ctx, host.Name, "compare", toolArgs, true)
	if err != nil {
		cliErr := remoteMCPErrorToCLI(host.Name, err)
		return buildCrossHostErrorAnswer(host.Name, req, started, cliErr), cliErr
	}
	if len(res.StructuredContent) == 0 {
		detail := remoteContentText(res.Content)
		if detail == "" {
			detail = "remote server returned no structured compare answer"
		}
		cliErr := exitClassf(2, "remote computer %q: %s", host.Name, detail)
		return buildCrossHostErrorAnswer(host.Name, req, started, cliErr), cliErr
	}

	var ans machineAnswer
	if err := json.Unmarshal(res.StructuredContent, &ans); err != nil {
		cliErr := exitClassf(2, "remote computer %q returned unreadable compare JSON: %v", host.Name, err)
		return buildCrossHostErrorAnswer(host.Name, req, started, cliErr), cliErr
	}
	if res.IsError && ans.ExitCode == 0 {
		ans.ExitCode = 2
	}
	ans.SchemaVersion = 1
	ans.Command = "compare"
	ans.Host = host.Name
	if ans.StartedAt == "" {
		ans.StartedAt = started.UTC().Format(time.RFC3339Nano)
	}
	if ans.FinishedAt == "" {
		finished := time.Now()
		ans.FinishedAt = finished.UTC().Format(time.RFC3339Nano)
		if ans.ElapsedMs == 0 {
			ans.ElapsedMs = max(0, finished.Sub(started).Milliseconds())
		}
	}
	if ans.Data == nil {
		ans.Data = map[string]interface{}{}
	}
	ans.Data["fromHost"] = host.Name
	ans.Data["toHost"] = host.Name
	ans.Data["source"] = req.Source
	ans.Data["target"] = req.Target
	ans.Data["byHash"] = req.ByHash
	ans.Data["strict"] = req.Strict
	if ans.Verdict == "" {
		switch {
		case ans.ExitCode == 0 && req.Strict:
			ans.Verdict = string(VerdictPassed)
		case ans.ExitCode == 0:
			ans.Verdict = string(VerdictDone)
		case ans.ExitCode == 1:
			ans.Verdict = string(VerdictFailed)
		default:
			ans.Verdict = string(VerdictNotProven)
		}
	}
	if ans.Status == "" {
		ans.Status, ans.Reason = machineStatusAndReason(Verdict(ans.Verdict), ans.ExitCode, ans.Reason, ans.Reason, len(ans.Items) > 0)
	}

	switch ans.ExitCode {
	case 0:
		return ans, nil
	case 1:
		msg := ans.Message
		if msg == "" {
			msg = fmt.Sprintf("compare on remote computer %q reported differences", host.Name)
		}
		return ans, recordedDefectError{defectf("%s", msg)}
	default:
		msg := ans.Message
		if msg == "" {
			msg = fmt.Sprintf("compare on remote computer %q failed (exit %d)", host.Name, ans.ExitCode)
		}
		if ans.Reason != "" {
			return ans, &jsonRefusalError{code: ans.ExitCode, reason: ans.Reason, err: errors.New(msg)}
		}
		return ans, exitClassf(ans.ExitCode, "%s", msg)
	}
}

func probeCrossHostEndpoint(ctx context.Context, pool *remoteMCPPool, ep crossHostEndpoint, path, side string) (compareEndpointProbe, error) {
	if ep.isLocal {
		info, err := os.Stat(filepath.Clean(path))
		if err != nil {
			return compareEndpointProbe{}, preRunError(fmt.Errorf("%s %q is not accessible: %w", side, path, err))
		}
		if info.IsDir() {
			return compareEndpointProbe{isDir: true, mod: info.ModTime()}, nil
		}
		if info.Mode().IsRegular() {
			return compareEndpointProbe{isDir: false, size: info.Size(), mod: info.ModTime()}, nil
		}
		return compareEndpointProbe{}, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("%s %q is neither a regular file nor a directory", side, path),
		}
	}
	return probeRemoteCompareEndpoint(ctx, pool, ep.host, path, side)
}

func probeRemoteCompareEndpoint(ctx context.Context, pool *remoteMCPPool, host remoteHost, path, side string) (compareEndpointProbe, error) {
	toolArgs := map[string]json.RawMessage{}
	if err := remoteSetJSON(toolArgs, "path", path); err != nil {
		return compareEndpointProbe{}, err
	}
	res, err := pool.callTool(ctx, host.Name, "file_info", toolArgs, true)
	if err != nil {
		return compareEndpointProbe{}, remoteMCPErrorToCLI(host.Name, err)
	}
	return parseRemoteFileInfoProbe(host.Name, path, side, res)
}

func parseRemoteFileInfoProbe(hostName, path, side string, res remoteMCPResult) (compareEndpointProbe, error) {
	if len(res.StructuredContent) == 0 {
		detail := remoteContentText(res.Content)
		if detail == "" {
			detail = "remote server returned no structured file_info answer"
		}
		return compareEndpointProbe{}, exitClassf(2, "remote computer %q (%s %q): %s", hostName, side, path, detail)
	}
	var env struct {
		ExitCode int                    `json:"exitCode"`
		Reason   string                 `json:"reason"`
		Message  string                 `json:"message"`
		Data     map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(res.StructuredContent, &env); err != nil {
		return compareEndpointProbe{}, exitClassf(2, "remote computer %q (%s %q) returned unreadable file_info JSON: %v", hostName, side, path, err)
	}
	if env.ExitCode != 0 || res.IsError {
		code := env.ExitCode
		if code == 0 {
			code = 2
		}
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = fmt.Sprintf("%s %q is not accessible on remote computer %q", side, path, hostName)
		} else if !strings.Contains(strings.ToLower(msg), strings.ToLower(hostName)) {
			msg = fmt.Sprintf("remote computer %q: %s", hostName, msg)
		}
		if env.Reason != "" {
			return compareEndpointProbe{}, &jsonRefusalError{code: code, reason: env.Reason, err: errors.New(msg)}
		}
		return compareEndpointProbe{}, exitClassf(code, "%s", msg)
	}
	kind, _ := env.Data["type"].(string)
	kind = strings.ToLower(strings.TrimSpace(kind))
	switch kind {
	case "folder", "dir", "directory", "network", "drive":
		return compareEndpointProbe{
			isDir: true,
			mod:   parseRemoteModTime(jsonStringField(env.Data, "modTime")),
		}, nil
	case "file", "":
		size, _ := jsonInt64Field(env.Data, "sizeBytes")
		hash := ""
		if cs, ok := env.Data["checksum"].(map[string]interface{}); ok {
			if val, ok := cs["value"].(string); ok && strings.TrimSpace(val) != "" {
				hash = strings.ToLower(strings.TrimSpace(val))
			}
		}
		return compareEndpointProbe{
			isDir: false,
			size:  size,
			mod:   parseRemoteModTime(jsonStringField(env.Data, "modTime")),
			hash:  hash,
		}, nil
	default:
		return compareEndpointProbe{}, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("%s %q on remote computer %q has unsupported type %q", side, path, hostName, kind),
		}
	}
}

func runCrossHostCompareFiles(
	ctx context.Context,
	pool *remoteMCPPool,
	from, to crossHostEndpoint,
	hostLabel string,
	req crossHostCompareRequest,
	srcProbe, dstProbe compareEndpointProbe,
	started time.Time,
) (machineAnswer, error) {
	var srcHash, dstHash string
	if req.ByHash && srcProbe.size == dstProbe.size {
		var (
			srcErr, dstErr error
			wg             sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			if srcProbe.hash != "" {
				srcHash = srcProbe.hash
				return
			}
			srcHash, srcErr = hashCrossHostSingleFile(ctx, pool, from, req.Source, "source")
		}()
		go func() {
			defer wg.Done()
			if dstProbe.hash != "" {
				dstHash = dstProbe.hash
				return
			}
			dstHash, dstErr = hashCrossHostSingleFile(ctx, pool, to, req.Target, "target")
		}()
		wg.Wait()

		if err := ctx.Err(); err != nil {
			return buildCrossHostStoppedAnswer(hostLabel, from.name, to.name, req, started), errRunStopped
		}
		if srcErr != nil {
			return buildCrossHostErrorAnswer(hostLabel, req, started, srcErr), srcErr
		}
		if dstErr != nil {
			return buildCrossHostErrorAnswer(hostLabel, req, started, dstErr), dstErr
		}
	}

	same := srcProbe.size == dstProbe.size
	if same && req.ByHash {
		same = strings.EqualFold(srcHash, dstHash)
	}

	var sameFiles, diffFiles int64
	diffs := make([]crossHostCompareDiff, 0)
	onlySource := make([]crossHostCompareFile, 0)
	onlyTarget := make([]crossHostCompareFile, 0)
	var items []outcomeItem

	if same {
		sameFiles = 1
	} else {
		diffFiles = 1
		rel := remoteBaseName(req.Target)
		diffs = append(diffs, crossHostCompareDiff{
			RelPath: rel,
			SrcSize: srcProbe.size,
			DstSize: dstProbe.size,
		})
		if req.Strict {
			items = append(items, outcomeItem{
				Kind:   "differ",
				Path:   rel,
				Reason: "differs between source and target",
			})
		}
	}

	numbers := map[string]interface{}{
		"onlyInSource":   int64(0),
		"onlyInTarget":   int64(0),
		"differentFiles": diffFiles,
		"sameFiles":      sameFiles,
		"totalSource":    int64(1),
		"totalTarget":    int64(1),
	}
	data := map[string]interface{}{
		"fromHost":       from.name,
		"toHost":         to.name,
		"source":         req.Source,
		"target":         req.Target,
		"byHash":         req.ByHash,
		"strict":         req.Strict,
		"onlyInSource":   int64(0),
		"onlyInTarget":   int64(0),
		"differentFiles": diffFiles,
		"sameFiles":      sameFiles,
		"diffs":          diffs,
		"onlySource":     onlySource,
		"onlyTarget":     onlyTarget,
	}
	if srcHash != "" {
		data["srcHash"] = srcHash
	}
	if dstHash != "" {
		data["dstHash"] = dstHash
	}

	verdict := VerdictDone
	exitCode := 0
	defectReason := ""
	msg := ""
	var retErr error

	if same {
		if req.Strict {
			verdict = VerdictPassed
		}
		if req.ByHash {
			msg = fmt.Sprintf("the two files have the same SHA-256 (%d bytes)", srcProbe.size)
		} else {
			msg = fmt.Sprintf("the two files have the same size (%d bytes)", srcProbe.size)
		}
	} else {
		if req.Strict {
			verdict = VerdictFailed
			exitCode = 1
			defectReason = compareDiffersReason
			msg = "the two files differ (--strict)"
			retErr = recordedDefectError{defectf("%s", msg)}
		} else {
			msg = fmt.Sprintf("the two files differ (src=%d, dst=%d bytes)", srcProbe.size, dstProbe.size)
		}
	}

	finished := time.Now()
	status, reason := machineStatusAndReason(verdict, exitCode, defectReason, "", len(items) > 0)
	ans := machineAnswer{
		SchemaVersion: 1,
		Command:       "compare",
		Host:          hostLabel,
		Status:        status,
		Verdict:       string(verdict),
		ExitCode:      exitCode,
		Reason:        reason,
		Message:       msg,
		ElapsedMs:     max(0, finished.Sub(started).Milliseconds()),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		FinishedAt:    finished.UTC().Format(time.RFC3339Nano),
		Numbers:       numbers,
		Items:         items,
		Data:          data,
	}
	return ans, retErr
}

func hashCrossHostSingleFile(ctx context.Context, pool *remoteMCPPool, ep crossHostEndpoint, path, side string) (string, error) {
	if ep.isLocal {
		sum, err := compareHashFile(filepath.Clean(path))
		if err != nil {
			if errors.Is(err, errCompareStopped) || errors.Is(err, errRunStopped) {
				return "", errRunStopped
			}
			return "", fmt.Errorf("could not hash %s %q: %w", side, path, err)
		}
		return hex.EncodeToString(sum), nil
	}

	// Prefer file_info with hash:"sha256" for single remote files.
	infoArgs := map[string]json.RawMessage{}
	if err := remoteSetJSON(infoArgs, "path", path); err != nil {
		return "", err
	}
	if err := remoteSetJSON(infoArgs, "hash", "sha256"); err != nil {
		return "", err
	}
	res, err := pool.callTool(ctx, ep.host.Name, "file_info", infoArgs, true)
	if err != nil {
		return "", remoteMCPErrorToCLI(ep.host.Name, err)
	}
	probe, perr := parseRemoteFileInfoProbe(ep.host.Name, path, side, res)
	if perr == nil && probe.hash != "" {
		return probe.hash, nil
	}
	if perr != nil {
		// Only fall back to checksum if file_info specifically lacked checksum support;
		// preserve access, missing, and network errors immediately.
		if code := failureExitCode(perr); code == 11 || code == 12 || code == 14 || code == 15 {
			return "", perr
		}
	}

	// Fallback: call checksum on the single file.
	sums, _, serr := callRemoteChecksumBatch(ctx, pool, ep.host, []string{path})
	if serr != nil {
		return "", serr
	}
	if h, ok := sums[normalizeRemotePathKey(path)]; ok && h != "" {
		return h, nil
	}
	if perr != nil {
		return "", perr
	}
	return "", exitClassf(2, "remote computer %q did not return a SHA-256 checksum for %s %q", ep.host.Name, side, path)
}

func runCrossHostCompareFolders(
	ctx context.Context,
	pool *remoteMCPPool,
	from, to crossHostEndpoint,
	hostLabel string,
	req crossHostCompareRequest,
	started time.Time,
) (machineAnswer, error) {
	var (
		srcScan, dstScan *folderScan
		srcErr, dstErr   error
		wg               sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		srcScan, srcErr = scanCrossHostFolder(ctx, pool, from, req.Source, "source")
	}()
	go func() {
		defer wg.Done()
		dstScan, dstErr = scanCrossHostFolder(ctx, pool, to, req.Target, "target")
	}()
	wg.Wait()

	if err := ctx.Err(); err != nil || runStopRequested() {
		return buildCrossHostStoppedAnswer(hostLabel, from.name, to.name, req, started), errRunStopped
	}
	if srcErr != nil {
		return buildCrossHostErrorAnswer(hostLabel, req, started, srcErr), srcErr
	}
	if dstErr != nil {
		return buildCrossHostErrorAnswer(hostLabel, req, started, dstErr), dstErr
	}

	res := compareScans(req.Source, req.Target, srcScan, dstScan)

	var hashProblems []string
	var causes causeKeeper
	causes.keep(srcScan.causes.get())
	causes.keep(dstScan.causes.get())

	if req.ByHash {
		hashProblems = hashCrossHostSameSizePairs(ctx, pool, from, to, res, srcScan, dstScan, &causes)
		if err := ctx.Err(); err != nil || runStopRequested() {
			return buildCrossHostStoppedAnswer(hostLabel, from.name, to.name, req, started), errRunStopped
		}
	}

	var (
		problems   []string
		unreadable []string
		collisions []string
		allItems   []outcomeItem
	)
	for _, e := range hashProblems {
		allItems = append(allItems, outcomeItem{Kind: "failed", Path: "pair", Reason: e})
	}
	if len(hashProblems) > 0 {
		problems = append(problems, strings.Join(hashProblems, "; "))
	}
	for _, side := range []struct {
		name string
		scan *folderScan
	}{{"source", srcScan}, {"target", dstScan}} {
		for _, e := range side.scan.errors {
			allItems = append(allItems, outcomeItem{Kind: "failed", Path: side.name, Reason: e})
			unreadable = append(unreadable, fmt.Sprintf("%s: %s", side.name, e))
		}
		if n := len(side.scan.errors); n > 0 {
			problems = append(problems, fmt.Sprintf("%d entries on the %s side could not be read", n, side.name))
		}
		if n := len(side.scan.collisions); n > 0 {
			keys := make([]string, 0, n)
			for key := range side.scan.collisions {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				allItems = append(allItems, outcomeItem{
					Kind:   "skipped",
					Path:   key,
					Reason: fmt.Sprintf("name collision on %s side", side.name),
				})
				collisions = append(collisions, fmt.Sprintf("%s: %s", side.name, key))
			}
			problems = append(problems, fmt.Sprintf("%d name(s) on the %s side differ only in case", n, side.name))
		}
	}

	// Build stable diffs / onlySource / onlyTarget slices (never nil).
	diffs := make([]crossHostCompareDiff, 0, len(res.Diffs))
	for _, d := range res.Diffs {
		diffs = append(diffs, crossHostCompareDiff{
			RelPath: d.relPath,
			SrcSize: d.srcSize,
			DstSize: d.dstSize,
		})
	}
	onlySource := make([]crossHostCompareFile, 0, len(res.OnlySource))
	for _, f := range res.OnlySource {
		mt := ""
		if !f.mod.IsZero() {
			mt = f.mod.Format(time.RFC3339Nano)
		}
		onlySource = append(onlySource, crossHostCompareFile{
			RelPath:   f.rel,
			SizeBytes: f.size,
			ModTime:   mt,
		})
	}
	onlyTarget := make([]crossHostCompareFile, 0, len(res.OnlyTarget))
	for _, f := range res.OnlyTarget {
		mt := ""
		if !f.mod.IsZero() {
			mt = f.mod.Format(time.RFC3339Nano)
		}
		onlyTarget = append(onlyTarget, crossHostCompareFile{
			RelPath:   f.rel,
			SizeBytes: f.size,
			ModTime:   mt,
		})
	}

	sameFiles := res.SameFiles
	diffFiles := res.DiffFiles
	verdict := VerdictDone
	exitCode := 0
	defectReason := ""
	failureReason := ""
	msg := ""
	var retErr error

	if len(problems) > 0 {
		verdict = VerdictNotProven
		classified := causes.classify(fmt.Errorf("compare could not verify everything: %s", strings.Join(problems, "; ")))
		exitCode = failureExitCode(classified)
		failureReason = jsonRefusalReason(classified)
		msg = classified.Error()
		retErr = classified
	} else if req.Strict {
		var diffNames []string
		if req.ByHash {
			for _, d := range res.Diffs {
				diffNames = append(diffNames, d.relPath)
			}
		} else {
			sameFiles = 0
			diffFiles = 0
			// Rebuild diffs to include equal-size pairs whose modTime differs.
			diffs = diffs[:0]
			for key, s := range srcScan.files {
				d, ok := dstScan.files[key]
				if !ok {
					continue
				}
				if s.size == d.size && sameModTime(s.mod, d.mod) {
					sameFiles++
				} else {
					diffFiles++
					diffNames = append(diffNames, s.rel)
					diffs = append(diffs, crossHostCompareDiff{
						RelPath: s.rel,
						SrcSize: s.size,
						DstSize: d.size,
					})
				}
			}
			sort.Slice(diffs, func(i, j int) bool { return diffs[i].RelPath < diffs[j].RelPath })
		}
		sort.Strings(diffNames)
		for _, rel := range diffNames {
			allItems = append(allItems, outcomeItem{Kind: "differ", Path: rel, Reason: "differs between source and target"})
		}
		for _, f := range onlySource {
			allItems = append(allItems, outcomeItem{Kind: "differ", Path: f.RelPath, Reason: "only in source"})
		}
		for _, f := range onlyTarget {
			allItems = append(allItems, outcomeItem{Kind: "differ", Path: f.RelPath, Reason: "only in target"})
		}

		totalDiff := res.OnlySourceFiles + res.OnlyTargetFiles + diffFiles
		if totalDiff > 0 {
			verdict = VerdictFailed
			exitCode = 1
			defectReason = compareDiffersReason
			msg = fmt.Sprintf("%d file(s) differ between the two trees (--strict)", totalDiff)
			retErr = recordedDefectError{defectf("%s", msg)}
		} else {
			verdict = VerdictPassed
			msg = "the trees hold the same files (--strict)"
		}
	} else {
		msg = fmt.Sprintf("compared %d source and %d target file(s): %d same, %d different, %d only in source, %d only in target",
			res.SourceTotalFiles, res.TargetTotalFiles, sameFiles, diffFiles, res.OnlySourceFiles, res.OnlyTargetFiles)
	}

	numbers := map[string]interface{}{
		"onlyInSource":   res.OnlySourceFiles,
		"onlyInTarget":   res.OnlyTargetFiles,
		"differentFiles": diffFiles,
		"sameFiles":      sameFiles,
		"totalSource":    res.SourceTotalFiles,
		"totalTarget":    res.TargetTotalFiles,
	}
	data := map[string]interface{}{
		"fromHost":       from.name,
		"toHost":         to.name,
		"source":         req.Source,
		"target":         req.Target,
		"byHash":         req.ByHash,
		"strict":         req.Strict,
		"onlyInSource":   res.OnlySourceFiles,
		"onlyInTarget":   res.OnlyTargetFiles,
		"differentFiles": diffFiles,
		"sameFiles":      sameFiles,
		"diffs":          diffs,
		"onlySource":     onlySource,
		"onlyTarget":     onlyTarget,
	}
	if len(unreadable) > 0 {
		data["unreadable"] = unreadable
	}
	if len(collisions) > 0 {
		data["collisions"] = collisions
	}

	items, moreItems := boundOutcomeItems(allItems)
	status, reason := machineStatusAndReason(verdict, exitCode, defectReason, failureReason, len(allItems) > 0)
	finished := time.Now()
	ans := machineAnswer{
		SchemaVersion: 1,
		Command:       "compare",
		Host:          hostLabel,
		Status:        status,
		Verdict:       string(verdict),
		ExitCode:      exitCode,
		Reason:        reason,
		Message:       msg,
		ElapsedMs:     max(0, finished.Sub(started).Milliseconds()),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		FinishedAt:    finished.UTC().Format(time.RFC3339Nano),
		Numbers:       numbers,
		Items:         items,
		MoreItems:     moreItems,
		Data:          data,
	}
	return ans, retErr
}

func scanCrossHostFolder(ctx context.Context, pool *remoteMCPPool, ep crossHostEndpoint, root, side string) (*folderScan, error) {
	if ep.isLocal {
		return scanFiles(filepath.Clean(root)), nil
	}
	return scanRemoteCompareFolder(ctx, pool, ep.host, root, side)
}

func scanRemoteCompareFolder(ctx context.Context, pool *remoteMCPPool, host remoteHost, root, side string) (*folderScan, error) {
	toolArgs := map[string]json.RawMessage{}
	if err := remoteSetJSON(toolArgs, "path", root); err != nil {
		return nil, err
	}
	if err := remoteSetJSON(toolArgs, "type", "file"); err != nil {
		return nil, err
	}
	// Omit "limit" so remote `list` uses its normal unlimited default; the MCP
	// schema requires limit >= 1 when present.
	res, err := pool.callTool(ctx, host.Name, "list", toolArgs, true)
	if err != nil {
		return nil, remoteMCPErrorToCLI(host.Name, err)
	}
	parsed, perr := parseRemoteListAnswer(host.Name, root, side, res)
	if perr != nil {
		return nil, perr
	}

	scan := &folderScan{
		files:      make(map[string]fileMeta, len(parsed.Data.Files)),
		collisions: make(map[string]bool),
	}

	if parsed.Data.RootUnreadable {
		code := parsed.ExitCode
		if code == 0 {
			code = 12
		}
		msg := strings.TrimSpace(parsed.Message)
		if msg == "" {
			msg = fmt.Sprintf("root folder %q on remote computer %q is unreadable", root, host.Name)
		}
		return nil, exitClassf(code, "%s", msg)
	}

	// A non-zero exit without partial files or unreadable entries is a hard
	// failure (missing root, permission denied, bad option, etc.).
	if parsed.ExitCode != 0 && !parsed.Data.HasFiles && len(parsed.Data.Unreadable) == 0 {
		msg := strings.TrimSpace(parsed.Message)
		if msg == "" {
			msg = fmt.Sprintf("list failed on remote computer %q for %s %q (exit %d)", host.Name, side, root, parsed.ExitCode)
		}
		if parsed.Reason != "" {
			return nil, &jsonRefusalError{code: parsed.ExitCode, reason: parsed.Reason, err: errors.New(msg)}
		}
		return nil, exitClassf(parsed.ExitCode, "%s", msg)
	}

	for _, f := range parsed.Data.Files {
		rel := filepath.FromSlash(strings.ReplaceAll(f.Path, `\`, "/"))
		key := strings.ToLower(strings.ReplaceAll(f.Path, `\`, "/"))
		meta := fileMeta{
			rel:  rel,
			size: f.SizeBytes,
			mod:  parseRemoteModTime(f.ModTime),
			link: f.Link != "",
		}
		if _, dup := scan.files[key]; dup {
			scan.collisions[key] = true
		}
		scan.files[key] = meta
		scan.count++
		scan.total += meta.size
	}

	for _, u := range parsed.Data.Unreadable {
		reason := strings.TrimSpace(u.Reason)
		if reason == "" {
			reason = strings.TrimSpace(u.ReasonCode)
		}
		if reason == "" {
			reason = "unreadable"
		}
		entry := u.Path
		if entry != "" {
			entry = fmt.Sprintf("%s: %s", entry, reason)
		} else {
			entry = reason
		}
		scan.errors = append(scan.errors, entry)
		if u.ReasonCode != "" {
			scan.causes.keep(exitClassForReasonCode(u.ReasonCode, parsed.ExitCode, entry))
		}
	}
	if parsed.Data.Incomplete && len(parsed.Data.Unreadable) == 0 {
		scan.errors = append(scan.errors, fmt.Sprintf("%s on remote computer %q reported an incomplete listing", root, host.Name))
	}
	if parsed.Data.Truncated {
		scan.errors = append(scan.errors, fmt.Sprintf("%s on remote computer %q returned a truncated listing", root, host.Name))
	}
	if parsed.ExitCode != 0 && len(scan.errors) > 0 {
		scan.causes.keep(exitClassf(parsed.ExitCode, "%s", parsed.Message))
	}
	sort.Strings(scan.errors)
	return scan, nil
}

func parseRemoteListAnswer(hostName, root, side string, res remoteMCPResult) (remoteListAnswer, error) {
	if len(res.StructuredContent) == 0 {
		detail := remoteContentText(res.Content)
		if detail == "" {
			detail = "remote server returned no structured list answer"
		}
		return remoteListAnswer{}, exitClassf(2, "remote computer %q (%s %q): %s", hostName, side, root, detail)
	}
	var raw struct {
		ExitCode int                        `json:"exitCode"`
		Reason   string                     `json:"reason"`
		Message  string                     `json:"message"`
		Data     map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(res.StructuredContent, &raw); err != nil {
		return remoteListAnswer{}, exitClassf(2, "remote computer %q (%s %q) returned unreadable list JSON: %v", hostName, side, root, err)
	}
	out := remoteListAnswer{
		ExitCode: raw.ExitCode,
		Reason:   raw.Reason,
		Message:  raw.Message,
	}
	if res.IsError && out.ExitCode == 0 {
		out.ExitCode = 2
	}
	if rawFiles, ok := raw.Data["files"]; ok && len(rawFiles) > 0 {
		var files []remoteListFileRow
		if err := json.Unmarshal(rawFiles, &files); err != nil {
			return remoteListAnswer{}, exitClassf(2, "remote computer %q (%s %q) returned invalid list files array: %v", hostName, side, root, err)
		}
		out.Data.HasFiles = true
		out.Data.Files = files
	}
	if rawUnr, ok := raw.Data["unreadable"]; ok && len(rawUnr) > 0 {
		var unr []remoteUnreadableRow
		if err := json.Unmarshal(rawUnr, &unr); err == nil {
			out.Data.Unreadable = unr
		}
	}
	if rawRU, ok := raw.Data["rootUnreadable"]; ok {
		_ = json.Unmarshal(rawRU, &out.Data.RootUnreadable)
	}
	if rawInc, ok := raw.Data["incomplete"]; ok {
		_ = json.Unmarshal(rawInc, &out.Data.Incomplete)
	}
	if rawTr, ok := raw.Data["truncated"]; ok {
		_ = json.Unmarshal(rawTr, &out.Data.Truncated)
	}
	return out, nil
}

func hashCrossHostSameSizePairs(
	ctx context.Context,
	pool *remoteMCPPool,
	from, to crossHostEndpoint,
	res *CompareResult,
	srcScan, dstScan *folderScan,
	causes *causeKeeper,
) []string {
	type hashPair struct {
		key    string
		rel    string
		srcAbs string
		dstAbs string
		size   int64
	}
	var pairs []hashPair
	for key, s := range srcScan.files {
		d, ok := dstScan.files[key]
		if !ok || s.size != d.size {
			continue
		}
		if srcScan.collisions[key] || dstScan.collisions[key] {
			continue
		}
		pairs = append(pairs, hashPair{
			key:    key,
			rel:    s.rel,
			srcAbs: joinCrossHostPath(from, res.SourceRoot, s.rel),
			dstAbs: joinCrossHostPath(to, res.TargetRoot, d.rel),
			size:   s.size,
		})
	}
	if len(pairs) == 0 {
		return nil
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].rel < pairs[j].rel })

	srcPaths := make([]string, len(pairs))
	dstPaths := make([]string, len(pairs))
	for i, p := range pairs {
		srcPaths[i] = p.srcAbs
		dstPaths[i] = p.dstAbs
	}

	var (
		srcSums, dstSums map[string]string
		srcErrs, dstErrs map[string]error
		srcFatal, dstFat error
		wg               sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		srcSums, srcErrs, srcFatal = hashCrossHostFileSet(ctx, pool, from, srcPaths)
	}()
	go func() {
		defer wg.Done()
		dstSums, dstErrs, dstFat = hashCrossHostFileSet(ctx, pool, to, dstPaths)
	}()
	wg.Wait()

	if srcFatal != nil {
		causes.keep(srcFatal)
	}
	if dstFat != nil {
		causes.keep(dstFat)
	}

	var problems []string
	for _, p := range pairs {
		srcKey := normalizeRemotePathKey(p.srcAbs)
		dstKey := normalizeRemotePathKey(p.dstAbs)

		if srcFatal != nil || dstFat != nil {
			res.SameFiles--
			res.SameSize -= p.size
			if srcFatal != nil {
				problems = append(problems, fmt.Sprintf("%s could not be hashed on %s: %v", p.rel, from.name, srcFatal))
			} else {
				problems = append(problems, fmt.Sprintf("%s could not be hashed on %s: %v", p.rel, to.name, dstFat))
			}
			continue
		}
		if err, ok := srcErrs[srcKey]; ok {
			res.SameFiles--
			res.SameSize -= p.size
			causes.keep(err)
			problems = append(problems, fmt.Sprintf("%s could not be hashed on %s: %v", p.rel, from.name, err))
			continue
		}
		if err, ok := dstErrs[dstKey]; ok {
			res.SameFiles--
			res.SameSize -= p.size
			causes.keep(err)
			problems = append(problems, fmt.Sprintf("%s could not be hashed on %s: %v", p.rel, to.name, err))
			continue
		}
		sh, sok := srcSums[srcKey]
		dh, dok := dstSums[dstKey]
		if !sok || sh == "" {
			res.SameFiles--
			res.SameSize -= p.size
			problems = append(problems, fmt.Sprintf("%s could not be hashed on %s: missing checksum", p.rel, from.name))
			continue
		}
		if !dok || dh == "" {
			res.SameFiles--
			res.SameSize -= p.size
			problems = append(problems, fmt.Sprintf("%s could not be hashed on %s: missing checksum", p.rel, to.name))
			continue
		}
		if !strings.EqualFold(sh, dh) {
			res.SameFiles--
			res.SameSize -= p.size
			res.DiffFiles++
			res.DiffSourceSize += p.size
			res.DiffTargetSize += p.size
			res.Diffs = append(res.Diffs, diffEntry{
				relPath: p.rel,
				srcSize: p.size,
				dstSize: p.size,
			})
		}
	}
	sort.Slice(res.Diffs, func(i, j int) bool { return res.Diffs[i].relPath < res.Diffs[j].relPath })
	return problems
}

func hashCrossHostFileSet(ctx context.Context, pool *remoteMCPPool, ep crossHostEndpoint, paths []string) (map[string]string, map[string]error, error) {
	sums := make(map[string]string, len(paths))
	errs := make(map[string]error)
	if len(paths) == 0 {
		return sums, errs, nil
	}
	if ep.isLocal {
		for _, p := range paths {
			if ctx.Err() != nil || runStopRequested() {
				return sums, errs, errRunStopped
			}
			sum, err := compareHashFile(p)
			if err != nil {
				if errors.Is(err, errCompareStopped) || errors.Is(err, errRunStopped) {
					return sums, errs, errRunStopped
				}
				errs[normalizeRemotePathKey(p)] = err
				continue
			}
			sums[normalizeRemotePathKey(p)] = hex.EncodeToString(sum)
		}
		return sums, errs, nil
	}

	for start := 0; start < len(paths); start += remoteCompareHashBatchSize {
		if ctx.Err() != nil || runStopRequested() {
			return sums, errs, errRunStopped
		}
		end := start + remoteCompareHashBatchSize
		if end > len(paths) {
			end = len(paths)
		}
		chunk := paths[start:end]
		chunkSums, chunkErrs, fatal := callRemoteChecksumBatch(ctx, pool, ep.host, chunk)
		if fatal != nil {
			return sums, errs, fatal
		}
		for k, v := range chunkSums {
			sums[k] = v
		}
		for k, v := range chunkErrs {
			errs[k] = v
		}
	}
	return sums, errs, nil
}

func callRemoteChecksumBatch(ctx context.Context, pool *remoteMCPPool, host remoteHost, chunk []string) (map[string]string, map[string]error, error) {
	sums := make(map[string]string, len(chunk))
	errs := make(map[string]error)
	toolArgs := map[string]json.RawMessage{}
	if err := remoteSetJSON(toolArgs, "algo", "sha256"); err != nil {
		return sums, errs, err
	}
	if len(chunk) == 1 {
		if err := remoteSetJSON(toolArgs, "path", chunk[0]); err != nil {
			return sums, errs, err
		}
	} else {
		if err := remoteSetJSON(toolArgs, "paths", chunk); err != nil {
			return sums, errs, err
		}
	}
	res, err := pool.callTool(ctx, host.Name, "checksum", toolArgs, true)
	if err != nil {
		return sums, errs, remoteMCPErrorToCLI(host.Name, err)
	}
	if len(res.StructuredContent) == 0 {
		detail := remoteContentText(res.Content)
		if detail == "" {
			detail = "remote server returned no structured checksum answer"
		}
		return sums, errs, exitClassf(2, "remote computer %q: %s", host.Name, detail)
	}

	var env struct {
		ExitCode int    `json:"exitCode"`
		Reason   string `json:"reason"`
		Message  string `json:"message"`
		Data     struct {
			Hash       string                `json:"hash"`
			Files      []hashFileEntry       `json:"files"`
			Unreadable []remoteUnreadableRow `json:"unreadable"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.StructuredContent, &env); err != nil {
		return sums, errs, exitClassf(2, "remote computer %q returned unreadable checksum JSON: %v", host.Name, err)
	}
	if env.ExitCode != 0 && len(env.Data.Files) == 0 && len(env.Data.Unreadable) == 0 && env.Data.Hash == "" {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = fmt.Sprintf("checksum failed on remote computer %q (exit %d)", host.Name, env.ExitCode)
		}
		return sums, errs, exitClassf(env.ExitCode, "%s", msg)
	}

	// Build lookup from requested paths by normalized full path and by base name fallback.
	requested := make(map[string]string, len(chunk))
	for _, p := range chunk {
		requested[normalizeRemotePathKey(p)] = p
	}
	for _, f := range env.Data.Files {
		h := strings.ToLower(strings.TrimSpace(f.Hash))
		if h == "" {
			continue
		}
		switch {
		case f.FullPath != "":
			sums[normalizeRemotePathKey(f.FullPath)] = h
		case f.Path != "":
			key := normalizeRemotePathKey(f.Path)
			if _, ok := requested[key]; ok {
				sums[key] = h
			} else if len(chunk) == 1 {
				sums[normalizeRemotePathKey(chunk[0])] = h
			} else {
				// Match suffix when remote hash returns relative path without fullPath.
				relSlash := strings.TrimLeft(key, "/")
				for reqKey := range requested {
					if strings.HasSuffix(reqKey, "/"+relSlash) {
						sums[reqKey] = h
						break
					}
				}
			}
		}
	}
	if len(chunk) == 1 && env.Data.Hash != "" {
		k := normalizeRemotePathKey(chunk[0])
		if _, ok := sums[k]; !ok {
			sums[k] = strings.ToLower(strings.TrimSpace(env.Data.Hash))
		}
	}
	for _, u := range env.Data.Unreadable {
		reason := strings.TrimSpace(u.Reason)
		if reason == "" {
			reason = "unreadable"
		}
		code := env.ExitCode
		if code == 0 {
			code = 11
		}
		uErr := exitClassForReasonCode(u.ReasonCode, code, reason)
		uKey := normalizeRemotePathKey(u.Path)
		if _, ok := requested[uKey]; ok {
			errs[uKey] = uErr
			continue
		}
		if len(chunk) == 1 {
			errs[normalizeRemotePathKey(chunk[0])] = uErr
			continue
		}
		relSlash := strings.TrimLeft(uKey, "/")
		for reqKey := range requested {
			if strings.HasSuffix(reqKey, "/"+relSlash) {
				errs[reqKey] = uErr
				break
			}
		}
	}
	return sums, errs, nil
}

func joinCrossHostPath(ep crossHostEndpoint, root, rel string) string {
	if ep.isLocal {
		return fsx.Under(filepath.Clean(root), rel)
	}
	normRel := strings.ReplaceAll(strings.TrimLeft(rel, `\/`), "/", `\`)
	if normRel == "" {
		return root
	}
	return joinRemoteWindowsPath(root, normRel)
}

func normalizeRemotePathKey(p string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"))
}

func remoteBaseName(p string) string {
	s := strings.TrimRight(p, `\/`)
	if idx := strings.LastIndexAny(s, `\/`); idx >= 0 {
		return s[idx+1:]
	}
	return s
}

func parseRemoteModTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Time{}
}

func exitClassForReasonCode(reasonCode string, fallbackCode int, msg string) error {
	switch strings.ToLower(strings.TrimSpace(reasonCode)) {
	case "permission", "access-denied", "access_denied":
		return exitClassf(12, "%s", msg)
	case "target-missing", "not-found", "not_found":
		return exitClassf(11, "%s", msg)
	case "io-error", "io_error":
		return exitClassf(14, "%s", msg)
	case "network", "unreachable":
		return exitClassf(15, "%s", msg)
	}
	if fallbackCode != 0 && fallbackCode != 2 {
		return exitClassf(fallbackCode, "%s", msg)
	}
	return exitClassf(2, "%s", msg)
}

func jsonStringField(m map[string]interface{}, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func jsonInt64Field(m map[string]interface{}, key string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	switch v := m[key].(type) {
	case float64:
		return int64(v), true
	case int64:
		return v, true
	case int:
		return int64(v), true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	}
	return 0, false
}

func boundOutcomeItems(all []outcomeItem) ([]outcomeItem, int) {
	if len(all) == 0 {
		return nil, 0
	}
	if len(all) <= maxOutcomeItems {
		return all, 0
	}
	return all[:maxOutcomeItems], len(all) - maxOutcomeItems
}

func buildCrossHostErrorAnswer(hostLabel string, req crossHostCompareRequest, started time.Time, err error) machineAnswer {
	code := failureExitCode(err)
	verdict := VerdictNotProven
	if errors.Is(err, errRunStopped) {
		verdict = VerdictStopped
	}
	status, reason := machineStatusAndReason(verdict, code, "", jsonRefusalReason(err), false)
	fromName := strings.TrimSpace(req.FromHost)
	if fromName == "" {
		fromName = crossHostLocalName
	}
	toName := strings.TrimSpace(req.ToHost)
	if toName == "" {
		toName = crossHostLocalName
	}
	finished := time.Now()
	return machineAnswer{
		SchemaVersion: 1,
		Command:       "compare",
		Host:          hostLabel,
		Status:        status,
		Verdict:       string(verdict),
		ExitCode:      code,
		Reason:        reason,
		Message:       err.Error(),
		ElapsedMs:     max(0, finished.Sub(started).Milliseconds()),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		FinishedAt:    finished.UTC().Format(time.RFC3339Nano),
		Data: map[string]interface{}{
			"fromHost": fromName,
			"toHost":   toName,
			"source":   req.Source,
			"target":   req.Target,
			"byHash":   req.ByHash,
			"strict":   req.Strict,
		},
	}
}

func buildCrossHostStoppedAnswer(hostLabel, fromName, toName string, req crossHostCompareRequest, started time.Time) machineAnswer {
	finished := time.Now()
	return machineAnswer{
		SchemaVersion: 1,
		Command:       "compare",
		Host:          hostLabel,
		Status:        "stopped",
		Verdict:       string(VerdictStopped),
		ExitCode:      16,
		Reason:        "stopped",
		Message:       "compare was stopped before completion",
		ElapsedMs:     max(0, finished.Sub(started).Milliseconds()),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		FinishedAt:    finished.UTC().Format(time.RFC3339Nano),
		Data: map[string]interface{}{
			"fromHost": fromName,
			"toHost":   toName,
			"source":   req.Source,
			"target":   req.Target,
			"byHash":   req.ByHash,
			"strict":   req.Strict,
		},
	}
}
