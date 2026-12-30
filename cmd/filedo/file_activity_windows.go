//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"filedo/servwire"

	"golang.org/x/sys/windows"
)

const (
	fileActivitySessionHintEnv = "FILEDO_SESSION_HINT_ID"
	fileActivityAskLimit       = 200 * time.Millisecond
)

// fileActivitySession identifies the calling session for cross-session file
// activity hints sent to filedoserv.
type fileActivitySession struct {
	ID      string
	Program string
}

var (
	// askFileActivityService sends one OpFileActivity request. It delegates
	// through a closure so test overrides of askIndexService (including
	// index_client_windows_test.go's init and useIndexPipe) apply automatically.
	askFileActivityService = func(ctx context.Context, req servwire.Request) (*servwire.Answer, error) {
		return askIndexService(ctx, req)
	}
	// fileActivityTimeout bounds each best-effort hint round trip.
	fileActivityTimeout = fileActivityAskLimit

	mcpFileActivitySessionSeq atomic.Uint64

	fileActivityBackoffMu       sync.Mutex
	fileActivityBackoffUntil    time.Time
	fileActivityBackoffDuration = 10 * time.Second
	fileActivityNow             = time.Now
)

// newMCPFileActivitySessionID appends a unique per-server suffix to base so
// concurrent MCP servers under the same host or env var never share one ID.
func newMCPFileActivitySessionID(base string) string {
	var raw [4]byte
	_, _ = rand.Read(raw[:])
	suffix := fmt.Sprintf("-mcp-%d-%d-%s", os.Getpid(), mcpFileActivitySessionSeq.Add(1), hex.EncodeToString(raw[:]))
	maxBase := servwire.MaxFileActivitySessionBytes - len(suffix)
	if maxBase <= 0 {
		return truncateUTF8Bytes(strings.TrimPrefix(suffix, "-"), servwire.MaxFileActivitySessionBytes)
	}
	cleaned := truncateUTF8Bytes(cleanIdentityToken(base), maxBase)
	if cleaned == "" {
		return truncateUTF8Bytes(strings.TrimPrefix(suffix, "-"), servwire.MaxFileActivitySessionBytes)
	}
	return cleaned + suffix
}

func resetFileActivityBackoff() {
	fileActivityBackoffMu.Lock()
	fileActivityBackoffUntil = time.Time{}
	fileActivityBackoffMu.Unlock()
}

func fileActivityInBackoff() bool {
	fileActivityBackoffMu.Lock()
	until := fileActivityBackoffUntil
	now := fileActivityNow()
	fileActivityBackoffMu.Unlock()
	return !until.IsZero() && now.Before(until)
}

func shouldBackoffFileActivity(ans *servwire.Answer, err error) bool {
	if ans != nil && !ans.OK && (ans.Refusal == servwire.RefusalBadRequest || ans.Refusal == servwire.RefusalProtocol) {
		return true
	}
	if err != nil && (errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, os.ErrNotExist) || errors.Is(err, servwire.ErrUntrustedServer)) {
		return true
	}
	return false
}

func noteFileActivityBackoff(ans *servwire.Answer, err error) {
	if !shouldBackoffFileActivity(ans, err) {
		return
	}
	d := fileActivityBackoffDuration
	if d <= 0 {
		return
	}
	fileActivityBackoffMu.Lock()
	fileActivityBackoffUntil = fileActivityNow().Add(d)
	fileActivityBackoffMu.Unlock()
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func normalizeFileActivityProgram(raw string) string {
	p := cleanIdentityToken(raw)
	if p == "" || strings.EqualFold(p, "unknown") {
		return ""
	}
	return truncateUTF8Bytes(p, servwire.MaxFileActivityProgramBytes)
}

func sanitizeFileActivityVersion(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || hasControlChar(v) || len(v) > servwire.MaxFileActivityVersionBytes {
		return ""
	}
	return v
}

func resolveFileActivitySession() fileActivitySession {
	return resolveFileActivitySessionWith(os.Getenv, os.Getpid(), ownAncestors)
}

var (
	ownAncestorsMu    sync.Mutex
	ownAncestorsKnown []agentAncestorProcess
)

// ownAncestors walks this process's ancestors once: they do not change, and the
// walk lists every process, which `engine serve` would pay on each small read.
// A walk that failed is tried again.
func ownAncestors() ([]agentAncestorProcess, error) {
	ownAncestorsMu.Lock()
	defer ownAncestorsMu.Unlock()
	if ownAncestorsKnown != nil {
		return ownAncestorsKnown, nil
	}
	found, err := defaultAgentAncestors(os.Getpid())
	if err != nil {
		return nil, err
	}
	ownAncestorsKnown = found
	return found, nil
}

func resolveFileActivitySessionWith(getenv func(string) string, selfPID int, ancestors func() ([]agentAncestorProcess, error)) fileActivitySession {
	if getenv == nil {
		getenv = os.Getenv
	}
	if hintID := cleanIdentityToken(getenv(fileActivitySessionHintEnv)); hintID != "" {
		return fileActivitySession{
			ID:      truncateUTF8Bytes(hintID, servwire.MaxFileActivitySessionBytes),
			Program: normalizeFileActivityProgram(getenv(agentMCPClientNameEnv)),
		}
	}

	var ci *agentMCPClientInfo
	clientName := cleanIdentityToken(getenv(agentMCPClientNameEnv))
	clientVer := cleanIdentityToken(getenv(agentMCPClientVersionEnv))
	if clientName != "" || clientVer != "" {
		ci = &agentMCPClientInfo{Name: clientName, Version: clientVer}
	}

	cfg := defaultAgentsConfig("")
	cfg.IDEnv = []string{defaultAgentIDEnv, "SZA_AGENT_ID"}
	ident := resolveCallerIdentity(cfg, agentIdentityOptions{
		ClientInfo: ci,
		Getenv:     getenv,
		SelfPID:    selfPID,
		Ancestors:  ancestors,
	})

	prog := ident.Program
	if ci != nil && ci.Name != "" {
		prog = ci.Name
	}
	return fileActivitySession{
		ID:      truncateUTF8Bytes(cleanIdentityToken(ident.ID), servwire.MaxFileActivitySessionBytes),
		Program: normalizeFileActivityProgram(prog),
	}
}

func isFileActivityDriveLetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// fileActivityLocalPath validates and normalizes a local regular file path for
// OpFileActivity. It rejects relative paths, UNC paths, raw device paths, bare
// drive roots, ADS stream paths, control chars, and overlong paths.
func fileActivityLocalPath(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" || hasControlChar(raw) || len(raw) > servwire.MaxFileActivityPathBytes {
		return "", false
	}
	p := raw
	if len(p) >= 8 && strings.EqualFold(p[:8], `\\?\UNC\`) {
		return "", false
	}
	if rest, ok := strings.CutPrefix(p, `\\?\`); ok {
		p = rest
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`) {
		return "", false
	}
	p = filepath.Clean(p)
	if len(p) < 4 || !isFileActivityDriveLetter(p[0]) || p[1] != ':' || p[2] != '\\' {
		return "", false
	}
	if strings.IndexByte(p[2:], ':') >= 0 {
		return "", false
	}
	p = strings.TrimRight(p, `\`)
	if len(p) < 4 || len(p) > servwire.MaxFileActivityPathBytes {
		return "", false
	}
	return p, true
}

func exchangeFileActivityWithSession(sess fileActivitySession, record []servwire.FileActivityEvent, query []string) (map[string][]servwire.FileActivityPeer, bool) {
	if sess.ID == "" {
		sess = resolveFileActivitySession()
	}
	sess.ID = truncateUTF8Bytes(cleanIdentityToken(sess.ID), servwire.MaxFileActivitySessionBytes)
	sess.Program = normalizeFileActivityProgram(sess.Program)
	if sess.ID == "" || askFileActivityService == nil {
		return nil, false
	}

	var cleanRecord []servwire.FileActivityEvent
	for _, ev := range record {
		if len(cleanRecord) >= servwire.MaxFileActivityBatch {
			break
		}
		if !servwire.IsFileActivityAction(ev.Action) {
			continue
		}
		p, ok := fileActivityLocalPath(ev.Path)
		if !ok {
			continue
		}
		cleanRecord = append(cleanRecord, servwire.FileActivityEvent{
			Path:    p,
			Action:  ev.Action,
			Version: sanitizeFileActivityVersion(ev.Version),
		})
	}

	var cleanQuery []string
	seenQuery := make(map[string]struct{}, len(query))
	for _, rawPath := range query {
		if len(cleanQuery) >= servwire.MaxFileActivityBatch {
			break
		}
		p, ok := fileActivityLocalPath(rawPath)
		if !ok {
			continue
		}
		key := strings.ToLower(p)
		if _, dup := seenQuery[key]; dup {
			continue
		}
		seenQuery[key] = struct{}{}
		cleanQuery = append(cleanQuery, p)
	}

	if len(cleanRecord) == 0 && len(cleanQuery) == 0 {
		return nil, true
	}
	if fileActivityInBackoff() {
		return nil, false
	}

	timeout := fileActivityTimeout
	if timeout <= 0 {
		timeout = fileActivityAskLimit
	}
	ctx, cancel := context.WithTimeout(inspectContext(), timeout)
	defer cancel()

	req := servwire.Request{
		Op: servwire.OpFileActivity,
		FileActivity: &servwire.FileActivityRequest{
			Session: sess.ID,
			Program: sess.Program,
			Record:  cleanRecord,
			Query:   cleanQuery,
		},
	}
	ans, err := askFileActivityService(ctx, req)
	if err != nil || ans == nil || !ans.OK || ans.FileActivity == nil {
		noteFileActivityBackoff(ans, err)
		return nil, false
	}

	byPath := make(map[string][]servwire.FileActivityPeer, len(ans.FileActivity.Files))
	for _, snap := range ans.FileActivity.Files {
		p, ok := fileActivityLocalPath(snap.Path)
		if !ok {
			continue
		}
		var peers []servwire.FileActivityPeer
		for _, peer := range snap.Others {
			if peer.Session == sess.ID {
				continue
			}
			peers = append(peers, peer)
		}
		if len(peers) > 0 {
			byPath[strings.ToLower(p)] = peers
		}
	}
	return byPath, true
}

func lookupFileActivityPeers(byPath map[string][]servwire.FileActivityPeer, path string) []servwire.FileActivityPeer {
	if len(byPath) == 0 {
		return nil
	}
	p, ok := fileActivityLocalPath(path)
	if !ok {
		return nil
	}
	return byPath[strings.ToLower(p)]
}

func recordFileActivityReadAndQueryWithSession(sess fileActivitySession, path, version string) []servwire.FileActivityPeer {
	p, ok := fileActivityLocalPath(path)
	if !ok {
		return nil
	}
	byPath, ok := exchangeFileActivityWithSession(
		sess,
		[]servwire.FileActivityEvent{{Path: p, Action: servwire.FileActivityActionRead, Version: version}},
		[]string{p},
	)
	if !ok {
		return nil
	}
	return byPath[strings.ToLower(p)]
}

func recordFileActivityReadAndQuery(path, version string) []servwire.FileActivityPeer {
	return recordFileActivityReadAndQueryWithSession(fileActivitySession{}, path, version)
}

func reportAndQueryFileActivityWithSession(sess fileActivitySession, events []servwire.FileActivityEvent, query []string) map[string][]servwire.FileActivityPeer {
	var cleanEvents []servwire.FileActivityEvent
	for _, ev := range events {
		if !servwire.IsFileActivityAction(ev.Action) {
			continue
		}
		p, ok := fileActivityLocalPath(ev.Path)
		if !ok {
			continue
		}
		cleanEvents = append(cleanEvents, servwire.FileActivityEvent{
			Path:    p,
			Action:  ev.Action,
			Version: sanitizeFileActivityVersion(ev.Version),
		})
	}

	var cleanQuery []string
	seenQuery := make(map[string]struct{}, len(query))
	for _, rawPath := range query {
		p, ok := fileActivityLocalPath(rawPath)
		if !ok {
			continue
		}
		key := strings.ToLower(p)
		if _, dup := seenQuery[key]; dup {
			continue
		}
		seenQuery[key] = struct{}{}
		cleanQuery = append(cleanQuery, p)
	}

	if len(cleanEvents) == 0 && len(cleanQuery) == 0 {
		return nil
	}

	out := make(map[string][]servwire.FileActivityPeer)
	for evIdx, qIdx := 0, 0; evIdx < len(cleanEvents) || qIdx < len(cleanQuery); {
		evEnd := min(evIdx+servwire.MaxFileActivityBatch, len(cleanEvents))
		qEnd := min(qIdx+servwire.MaxFileActivityBatch, len(cleanQuery))
		byPath, ok := exchangeFileActivityWithSession(sess, cleanEvents[evIdx:evEnd], cleanQuery[qIdx:qEnd])
		if !ok {
			break
		}
		for k, v := range byPath {
			out[k] = v
		}
		evIdx = evEnd
		qIdx = qEnd
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func reportAndQueryFileActivity(events []servwire.FileActivityEvent, query []string) map[string][]servwire.FileActivityPeer {
	return reportAndQueryFileActivityWithSession(fileActivitySession{}, events, query)
}

func recordFileActivityTouchWithSession(sess fileActivitySession, action, path, version string) {
	if !servwire.IsFileActivityAction(action) {
		return
	}
	p, ok := fileActivityLocalPath(path)
	if !ok {
		return
	}
	exchangeFileActivityWithSession(
		sess,
		[]servwire.FileActivityEvent{{Path: p, Action: action, Version: version}},
		nil,
	)
}

func recordFileActivityTouch(action, path, version string) {
	recordFileActivityTouchWithSession(fileActivitySession{}, action, path, version)
}

func recordFileActivityTouchesWithSession(sess fileActivitySession, events []servwire.FileActivityEvent) {
	if len(events) == 0 {
		return
	}
	reportAndQueryFileActivityWithSession(sess, events, nil)
}

func recordFileActivityTouches(events []servwire.FileActivityEvent) {
	recordFileActivityTouchesWithSession(fileActivitySession{}, events)
}

func queryFileActivityPeers(path string) []servwire.FileActivityPeer {
	p, ok := fileActivityLocalPath(path)
	if !ok {
		return nil
	}
	byPath, ok := exchangeFileActivityWithSession(fileActivitySession{}, nil, []string{p})
	if !ok {
		return nil
	}
	return byPath[strings.ToLower(p)]
}

func formatFileActivityAgo(agoSeconds int64) string {
	if agoSeconds <= 0 {
		return "just now"
	}
	if agoSeconds == 1 {
		return "1 second ago"
	}
	if agoSeconds < 60 {
		return fmt.Sprintf("%d seconds ago", agoSeconds)
	}
	mins := agoSeconds / 60
	if mins == 1 {
		return "1 minute ago"
	}
	if mins < 60 {
		return fmt.Sprintf("%d minutes ago", mins)
	}
	hours := mins / 60
	if hours == 1 {
		return "1 hour ago"
	}
	return fmt.Sprintf("%d hours ago", hours)
}

func isNewerFileActivityPeer(a, b servwire.FileActivityPeer) bool {
	if !a.At.IsZero() && !b.At.IsZero() {
		if cmp := a.At.Compare(b.At); cmp != 0 {
			return cmp > 0
		}
	}
	return a.AgoSeconds < b.AgoSeconds
}

func isMutationFileActivityAction(action string) bool {
	switch action {
	case servwire.FileActivityActionWrite,
		servwire.FileActivityActionReplace,
		servwire.FileActivityActionDelete,
		servwire.FileActivityActionMove:
		return true
	}
	return false
}

func formatFileActivityActor(program string) string {
	prog := normalizeFileActivityProgram(program)
	if prog == "" {
		return "another session"
	}
	return "another session (" + prog + ")"
}

// formatOtherSessionHint formats a compact human-readable hint from peer
// activity records. It attributes "this version" strictly when a mutation peer
// matches actualVersion to avoid false attribution on external disk edits.
func formatOtherSessionHint(peers []servwire.FileActivityPeer, actualVersion string) string {
	if len(peers) == 0 {
		return ""
	}
	actual := strings.TrimSpace(actualVersion)

	matchedIdx := -1
	for i, p := range peers {
		if !isMutationFileActivityAction(p.Action) {
			continue
		}
		versionMatch := actual != "" && p.Version != "" && strings.EqualFold(p.Version, actual)
		missingMatch := actual == versionTokenMissing &&
			(p.Action == servwire.FileActivityActionDelete || p.Action == servwire.FileActivityActionMove)
		if !versionMatch && !missingMatch {
			continue
		}
		if matchedIdx < 0 || isNewerFileActivityPeer(p, peers[matchedIdx]) {
			matchedIdx = i
		}
	}

	if matchedIdx >= 0 {
		p := peers[matchedIdx]
		verb := "touched this version"
		switch p.Action {
		case servwire.FileActivityActionWrite:
			verb = "wrote this version"
		case servwire.FileActivityActionReplace:
			verb = "edited this version"
		case servwire.FileActivityActionDelete:
			verb = "deleted this file"
		case servwire.FileActivityActionMove:
			verb = "moved this file"
		}
		return fmt.Sprintf("%s %s %s", formatFileActivityActor(p.Program), verb, formatFileActivityAgo(p.AgoSeconds))
	}

	newestIdx := 0
	for i := 1; i < len(peers); i++ {
		if isNewerFileActivityPeer(peers[i], peers[newestIdx]) {
			newestIdx = i
		}
	}
	p := peers[newestIdx]
	verb := "touched this file"
	earlierVersion := actual != "" && p.Version != "" && !strings.EqualFold(p.Version, actual)
	switch p.Action {
	case servwire.FileActivityActionRead:
		verb = "read this file"
	case servwire.FileActivityActionWrite:
		if earlierVersion {
			verb = "wrote an earlier version"
		} else {
			verb = "wrote this file"
		}
	case servwire.FileActivityActionReplace:
		if earlierVersion {
			verb = "edited an earlier version"
		} else {
			verb = "edited this file"
		}
	case servwire.FileActivityActionDelete:
		verb = "deleted this file"
	case servwire.FileActivityActionMove:
		verb = "moved this file"
	}
	return fmt.Sprintf("%s %s %s", formatFileActivityActor(p.Program), verb, formatFileActivityAgo(p.AgoSeconds))
}
