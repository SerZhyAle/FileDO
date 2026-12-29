//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Shared remote read-only folder guard (FILEDO-1794).
//
// Both CLI --host writes, MCP remote writes, and future cross-computer
// copy/move share this single check before sending any mutating operation to a
// remote computer. When host.ReadOnly is empty, zero remote calls are made.
// When host.ReadOnly is non-empty, every refusal is unconditional (no caller
// flag lifts it) and probe failures fail closed.

const reasonRemoteReadOnly = "read-only"

// remoteReadOnlyCheckMode selects whether a target is checked only at/under
// read-only folders or also as a parent directory containing one.
type remoteReadOnlyCheckMode uint8

const (
	// remoteCheckAtOrUnder refuses when a target is a read-only folder or inside it.
	remoteCheckAtOrUnder remoteReadOnlyCheckMode = iota
	// remoteCheckAtOrUnderAndParent refuses when a target is at/under a read-only
	// folder OR is a parent directory containing a read-only folder.
	remoteCheckAtOrUnderAndParent
)

// remoteReadOnlyTarget describes one path or wildcard pattern to validate.
type remoteReadOnlyTarget struct {
	Path     string
	Mode     remoteReadOnlyCheckMode
	Wildcard bool
}

// remoteReadOnlyRequest describes one mutating remote operation to guard.
type remoteReadOnlyRequest struct {
	Operation string
	Targets   []remoteReadOnlyTarget
}

// remoteReadOnlyRefusalError holds the structured details of a read-only
// refusal. It is always wrapped inside *jsonRefusalError with exit class 10 and
// reason "read-only".
type remoteReadOnlyRefusalError struct {
	Host           string
	ReadOnlyFolder string
	Target         string
	ResolvedTarget string
	Operation      string
	ParentContains bool
	Wildcard       bool
	Message        string
}

func (e *remoteReadOnlyRefusalError) Error() string { return e.Message }

func newRemoteReadOnlyRefusal(host remoteHost, op, readOnlyFolder, target, resolvedTarget string, parentContains, wildcard bool) error {
	opName := strings.TrimSpace(op)
	if opName == "" {
		opName = "remote operation"
	}
	kindWord := "target"
	if wildcard {
		kindWord = "pattern"
	}
	relation := "hits read-only folder"
	if parentContains {
		relation = "contains read-only folder"
	} else if wildcard {
		relation = "can affect read-only folder"
	}
	resolvedNote := ""
	if resolvedTarget != "" && !strings.EqualFold(resolvedTarget, target) {
		resolvedNote = fmt.Sprintf(` (resolved to "%s")`, resolvedTarget)
	}
	msg := fmt.Sprintf(
		`refused %s on remote computer "%s": %s "%s"%s %s "%s" (configured in cli-settings.json; no flag lifts this refusal)`,
		opName, host.Name, kindWord, target, resolvedNote, relation, readOnlyFolder,
	)
	return &jsonRefusalError{
		code:   10,
		reason: reasonRemoteReadOnly,
		err: &remoteReadOnlyRefusalError{
			Host:           host.Name,
			ReadOnlyFolder: readOnlyFolder,
			Target:         target,
			ResolvedTarget: resolvedTarget,
			Operation:      opName,
			ParentContains: parentContains,
			Wildcard:       wildcard,
			Message:        msg,
		},
	}
}

func remoteGuardFailClosed(host remoteHost, op, detail string, cause error) error {
	opName := strings.TrimSpace(op)
	if opName == "" {
		opName = "remote operation"
	}
	msg := fmt.Sprintf("refused %s on remote computer %q: could not verify read-only folders (%s); failing closed", opName, host.Name, detail)
	if cause != nil {
		var re *remoteMCPError
		if errors.As(cause, &re) {
			switch re.Kind {
			case remoteErrUnknownHost:
				return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: errors.New(msg)}
			case remoteErrUnreachable, remoteErrTransportDrop:
				return exitClassf(15, "%s", msg)
			case remoteErrNoFileDO:
				return exitClassf(11, "%s", msg)
			}
		}
	}
	return exitClassf(2, "%s", msg)
}

// guardRemoteWriteTargets checks non-wildcard write/replace targets (at-or-under).
func guardRemoteWriteTargets(ctx context.Context, host remoteHost, pool *remoteMCPPool, op string, targets ...string) error {
	items := make([]remoteReadOnlyTarget, 0, len(targets))
	for _, t := range targets {
		items = append(items, remoteReadOnlyTarget{
			Path: t,
			Mode: remoteCheckAtOrUnder,
		})
	}
	return guardRemoteReadOnly(ctx, host, pool, remoteReadOnlyRequest{Operation: op, Targets: items})
}

// guardRemoteWildcardTargets checks delete or replace-text paths/patterns.
// Wildcard characters ('*' and '?') are interpreted only on targets that contain them.
func guardRemoteWildcardTargets(ctx context.Context, host remoteHost, pool *remoteMCPPool, op string, checkParentContains bool, patterns ...string) error {
	mode := remoteCheckAtOrUnder
	if checkParentContains {
		mode = remoteCheckAtOrUnderAndParent
	}
	items := make([]remoteReadOnlyTarget, 0, len(patterns))
	for _, p := range patterns {
		items = append(items, remoteReadOnlyTarget{
			Path:     p,
			Mode:     mode,
			Wildcard: hasRemoteWildcard(p),
		})
	}
	return guardRemoteReadOnly(ctx, host, pool, remoteReadOnlyRequest{Operation: op, Targets: items})
}

// guardRemoteCopyMove checks copy or move operations. For move, sources undergo
// both at-or-under and parent-contains checks. For copy, sources are read-only
// and are allowed inside readOnly folders when the destination is outside.
// When destination is a target folder, both destination and join(destination,
// basename(src)) are checked for every source.
func guardRemoteCopyMove(ctx context.Context, host remoteHost, pool *remoteMCPPool, op string, sources []string, destination, to string, isMove bool) error {
	if len(host.ReadOnly) == 0 {
		return nil
	}
	items := make([]remoteReadOnlyTarget, 0, len(sources)*2+2)
	if isMove {
		for _, src := range sources {
			items = append(items, remoteReadOnlyTarget{
				Path:     src,
				Mode:     remoteCheckAtOrUnderAndParent,
				Wildcard: hasRemoteWildcard(src),
			})
		}
	}
	if destination != "" {
		items = append(items, remoteReadOnlyTarget{
			Path: destination,
			Mode: remoteCheckAtOrUnder,
		})
		for _, src := range sources {
			if base := remoteWindowsBase(src); base != "" {
				joined := joinRemoteWindowsPath(destination, base)
				items = append(items, remoteReadOnlyTarget{
					Path:     joined,
					Mode:     remoteCheckAtOrUnderAndParent,
					Wildcard: hasRemoteWildcard(joined),
				})
			}
		}
	}
	if to != "" {
		items = append(items, remoteReadOnlyTarget{
			Path: to,
			Mode: remoteCheckAtOrUnderAndParent,
		})
	}
	return guardRemoteReadOnly(ctx, host, pool, remoteReadOnlyRequest{Operation: op, Targets: items})
}

// guardRemoteUndoRestore checks a remote undo run by querying `undo` with
// `dry-run: true` when host.ReadOnly is non-empty, verifying that the remote
// reported `data.affectedPaths`, and checking every reported path for both
// at-or-under and parent-contains hits against host.ReadOnly.
func guardRemoteUndoRestore(ctx context.Context, host remoteHost, pool *remoteMCPPool, runID int64) error {
	if len(host.ReadOnly) == 0 {
		return nil
	}
	if pool == nil {
		return remoteGuardFailClosed(host, "undo", "remote client pool is unavailable", nil)
	}
	if runID <= 0 {
		return remoteGuardFailClosed(host, "undo", fmt.Sprintf("invalid undo run id %d", runID), nil)
	}
	idJSON, err := json.Marshal(runID)
	if err != nil {
		return remoteGuardFailClosed(host, "undo", err.Error(), err)
	}
	args := map[string]json.RawMessage{
		"run-id":  idJSON,
		"dry-run": json.RawMessage("true"),
	}
	res, cerr := pool.callTool(ctx, host.Name, "undo", args, true)
	if cerr != nil {
		return remoteGuardFailClosed(host, "undo", cerr.Error(), cerr)
	}
	env, perr := parseRemoteToolEnvelope(res)
	if perr != nil {
		return remoteGuardFailClosed(host, "undo", perr.Error(), perr)
	}
	if res.IsError || env.ExitCode != 0 {
		detail := strings.TrimSpace(env.Message)
		if detail == "" {
			detail = fmt.Sprintf("remote undo dry-run exited with code %d", env.ExitCode)
		}
		return remoteGuardFailClosed(host, "undo", detail, nil)
	}
	paths, ok, errDetail := extractUndoAffectedPaths(env.Data)
	if !ok {
		return remoteGuardFailClosed(host, "undo", errDetail, nil)
	}
	if len(paths) == 0 {
		return nil
	}
	targets := make([]remoteReadOnlyTarget, 0, len(paths))
	for _, p := range paths {
		targets = append(targets, remoteReadOnlyTarget{
			Path: p,
			Mode: remoteCheckAtOrUnderAndParent,
		})
	}
	return guardRemoteReadOnly(ctx, host, pool, remoteReadOnlyRequest{
		Operation: "undo",
		Targets:   targets,
	})
}

func extractUndoAffectedPaths(data map[string]json.RawMessage) ([]string, bool, string) {
	if data == nil {
		return nil, false, "remote undo dry-run omitted data.affectedPaths"
	}
	raw, exists := data["affectedPaths"]
	if !exists {
		return nil, false, "remote undo dry-run omitted data.affectedPaths (update FileDO on the remote computer)"
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false, "remote undo dry-run returned null data.affectedPaths"
	}
	var rawList []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawList); err != nil {
		return nil, false, "remote undo dry-run returned invalid data.affectedPaths (expected string array)"
	}
	paths := make([]string, 0, len(rawList))
	for i, item := range rawList {
		s, err := parseJSONStringField(item, fmt.Sprintf("data.affectedPaths[%d]", i))
		if err != nil {
			return nil, false, fmt.Sprintf("remote undo dry-run returned invalid data.affectedPaths[%d]", i)
		}
		if strings.TrimSpace(s) == "" || hasControlChar(s) {
			return nil, false, fmt.Sprintf("remote undo dry-run returned empty or invalid path at data.affectedPaths[%d]", i)
		}
		paths = append(paths, s)
	}
	return paths, true, ""
}

// guardRemoteReadOnly is the single authoritative read-only folder guard.
func guardRemoteReadOnly(ctx context.Context, host remoteHost, pool *remoteMCPPool, req remoteReadOnlyRequest) error {
	if len(host.ReadOnly) == 0 {
		return nil
	}
	if len(req.Targets) == 0 {
		return nil
	}
	op := strings.TrimSpace(req.Operation)
	if op == "" {
		op = "remote operation"
	}

	type roEntry struct {
		configured string
		lexical    remoteLexicalPath
		ancestors  []ancestorProbe
	}
	roEntries := make([]roEntry, 0, len(host.ReadOnly))
	roLexical := make([]roComparable, 0, len(host.ReadOnly))
	for i, rawRO := range host.ReadOnly {
		if strings.TrimSpace(rawRO) == "" || hasControlChar(rawRO) {
			return remoteGuardFailClosed(host, op, fmt.Sprintf("readOnly[%d] entry in cli-settings.json is empty or invalid", i), nil)
		}
		parsed := parseRemoteLexicalPath(normalizeRemoteReadOnlyEntry(rawRO), false)
		if parsed.kind == remotePathInvalid {
			return remoteGuardFailClosed(host, op, fmt.Sprintf("readOnly[%d] %q cannot be parsed: %v", i, rawRO, parsed.err), parsed.err)
		}
		entry := roEntry{
			configured: rawRO,
			lexical:    parsed,
		}
		if parsed.isAbsolute() {
			roLexical = append(roLexical, roComparable{
				configured: rawRO,
				path:       parsed,
			})
		}
		roEntries = append(roEntries, entry)
	}

	type targetEntry struct {
		target    remoteReadOnlyTarget
		parsed    remoteLexicalPath
		ancestors []ancestorProbe
	}
	targetEntries := make([]targetEntry, 0, len(req.Targets))
	for _, tgt := range req.Targets {
		parsed := parseRemoteLexicalPath(tgt.Path, tgt.Wildcard)
		if parsed.kind == remotePathInvalid {
			return remoteGuardFailClosed(host, op, fmt.Sprintf("target %q cannot be parsed: %v", tgt.Path, parsed.err), parsed.err)
		}
		if parsed.unsafeWildTail {
			return remoteGuardFailClosed(host, op, fmt.Sprintf("wildcard pattern %q contains '..' after a wildcard or a wildcard in its root", tgt.Path), nil)
		}
		// Immediate lexical check against configured absolute readOnly folders.
		if parsed.isAbsolute() && len(roLexical) > 0 {
			if err := checkTargetAgainstReadOnly(host, op, tgt, parsed, "", roLexical); err != nil {
				return err
			}
		}
		targetEntries = append(targetEntries, targetEntry{
			target: tgt,
			parsed: parsed,
		})
	}

	if pool == nil {
		return remoteGuardFailClosed(host, op, "remote client pool is unavailable", nil)
	}

	// Build one deduplicated batched exists(resolve=true) request containing:
	// (a) every configured host.ReadOnly folder and its walk-up ancestors,
	// (b) every target path and its walk-up ancestors,
	// (c) static parent directories of wildcard patterns and their walk-up ancestors.
	querySet := make(map[string]struct{})
	queryPaths := make([]string, 0, len(roEntries)*2+len(targetEntries)*4)
	addQuery := func(q string) {
		key := strings.ToLower(q)
		if _, exists := querySet[key]; exists {
			return
		}
		querySet[key] = struct{}{}
		queryPaths = append(queryPaths, q)
	}
	for i := range roEntries {
		anc := buildAncestorProbes(roEntries[i].lexical)
		roEntries[i].ancestors = anc
		for _, a := range anc {
			addQuery(a.query)
		}
	}
	for i := range targetEntries {
		anc := buildAncestorProbes(targetEntries[i].parsed)
		targetEntries[i].ancestors = anc
		for _, a := range anc {
			addQuery(a.query)
		}
	}

	answersByKey, partialExists, err := fetchRemoteExistsResolved(ctx, host, pool, op, queryPaths)
	if err != nil {
		return err
	}

	// Resolve all readOnly entries; keep both configured lexical forms and
	// remote finalPath forms so links in settings protect both spellings.
	roAll := make([]roComparable, 0, len(roEntries)*2)
	roAll = append(roAll, roLexical...)
	seenRO := make(map[string]struct{}, len(roAll))
	for _, rc := range roAll {
		seenRO[strings.ToLower(rc.configured+"\x00"+rc.path.canonicalStatic())] = struct{}{}
	}
	for _, re := range roEntries {
		resolved, found, rerr := resolveFromExistsAnswers(host, op, re.configured, re.lexical, re.ancestors, answersByKey, true, partialExists)
		if rerr != nil {
			return rerr
		}
		if found {
			k := strings.ToLower(re.configured + "\x00" + resolved.canonicalStatic())
			if _, dup := seenRO[k]; !dup {
				seenRO[k] = struct{}{}
				roAll = append(roAll, roComparable{
					configured: re.configured,
					path:       resolved,
				})
			}
		} else if !re.lexical.isAbsolute() {
			return remoteGuardFailClosed(host, op, fmt.Sprintf("readOnly folder %q could not be resolved on remote computer", re.configured), nil)
		}
	}

	// Check every target (resolved via finalPath / deepest existing ancestor)
	// against all lexical and resolved readOnly folders.
	for _, te := range targetEntries {
		resolved, found, rerr := resolveFromExistsAnswers(host, op, te.target.Path, te.parsed, te.ancestors, answersByKey, false, partialExists)
		if rerr != nil {
			return rerr
		}
		resolvedDisplay := ""
		candidate := te.parsed
		if found {
			resolved.wildSegs = te.parsed.wildSegs
			candidate = resolved
			resolvedDisplay = resolved.canonicalWithWild()
		} else if !te.parsed.isAbsolute() {
			return remoteGuardFailClosed(host, op, fmt.Sprintf("target %q could not be resolved on remote computer", te.target.Path), nil)
		}
		if err := checkTargetAgainstReadOnly(host, op, te.target, candidate, resolvedDisplay, roAll); err != nil {
			return err
		}
	}
	return nil
}

type roComparable struct {
	configured string
	path       remoteLexicalPath
}

func checkTargetAgainstReadOnly(host remoteHost, op string, tgt remoteReadOnlyTarget, candidate remoteLexicalPath, resolvedDisplay string, roList []roComparable) error {
	checkParent := tgt.Mode == remoteCheckAtOrUnderAndParent
	for _, ro := range roList {
		if !strings.EqualFold(candidate.root, ro.path.root) {
			continue
		}
		if len(candidate.wildSegs) > 0 {
			if hit, parentHit := wildcardHitsReadOnly(candidate.staticSegs, candidate.wildSegs, ro.path.staticSegs, checkParent); hit {
				return newRemoteReadOnlyRefusal(host, op, ro.configured, tgt.Path, resolvedDisplay, parentHit, true)
			}
			continue
		}
		if pathSegsEqualOrUnder(candidate.staticSegs, ro.path.staticSegs) {
			return newRemoteReadOnlyRefusal(host, op, ro.configured, tgt.Path, resolvedDisplay, false, false)
		}
		if checkParent && pathSegsStrictAncestor(candidate.staticSegs, ro.path.staticSegs) {
			return newRemoteReadOnlyRefusal(host, op, ro.configured, tgt.Path, resolvedDisplay, true, false)
		}
	}
	return nil
}

func pathSegsEqualOrUnder(target, ro []string) bool {
	if len(target) < len(ro) {
		return false
	}
	for i := range ro {
		if !strings.EqualFold(target[i], ro[i]) {
			return false
		}
	}
	return true
}

func pathSegsStrictAncestor(target, ro []string) bool {
	if len(target) >= len(ro) {
		return false
	}
	for i := range target {
		if !strings.EqualFold(target[i], ro[i]) {
			return false
		}
	}
	return true
}

func wildcardHitsReadOnly(prefixSegs, wildSegs, roSegs []string, checkParent bool) (hit bool, parentHit bool) {
	// If the static parent itself is already at or under readOnly, every match is inside readOnly.
	if pathSegsEqualOrUnder(prefixSegs, roSegs) {
		return true, false
	}
	// Static prefix must match the start of roSegs up to len(prefixSegs).
	if !pathSegsStrictAncestor(prefixSegs, roSegs) {
		return false, false
	}
	patLen := len(prefixSegs) + len(wildSegs)
	limit := min(patLen, len(roSegs))
	for i := len(prefixSegs); i < limit; i++ {
		if !matchRemoteWildcardSegment(wildSegs[i-len(prefixSegs)], roSegs[i]) {
			return false, false
		}
	}
	if patLen < len(roSegs) {
		// Pattern matches an ancestor directory of readOnly.
		if checkParent {
			return true, true
		}
		return false, false
	}
	// patLen >= len(roSegs): pattern matches readOnly itself or entries beneath it.
	return true, false
}

// matchRemoteWildcardSegment matches a single Windows wildcard segment ('*' and
// '?' only, case-insensitive, treating '[' literally). When a wildcard segment
// also carries an 8.3 tilde alias shape (e.g. BACKU~1*), it conservatively
// matches long names sharing the prefix before '~'.
func matchRemoteWildcardSegment(pattern, name string) bool {
	p := []rune(strings.ToLower(pattern))
	s := []rune(strings.ToLower(name))
	if globMatchRunes(p, s) {
		return true
	}
	return matchWildcardShortAlias(strings.ToLower(pattern), strings.ToLower(name))
}

func matchWildcardShortAlias(patLower, nameLower string) bool {
	tilde := strings.IndexByte(patLower, '~')
	if tilde < 0 {
		return false
	}
	right := patLower[tilde+1:]
	if right == "" {
		return false
	}
	first := right[0]
	if (first < '0' || first > '9') && first != '*' && first != '?' {
		return false
	}
	// Short 8.3 names only exist for names longer than 8 chars or containing spaces/dots/non-ASCII.
	if len(nameLower) <= 8 && !strings.ContainsAny(nameLower, " .") {
		ascii := true
		for i := 0; i < len(nameLower); i++ {
			if nameLower[i] >= 0x80 {
				ascii = false
				break
			}
		}
		if ascii {
			return false
		}
	}
	left := patLower[:tilde]
	return globMatchRunes([]rune(left+"*"), []rune(nameLower))
}

func globMatchRunes(p, s []rune) bool {
	pi, si := 0, 0
	star := -1
	match := 0
	for si < len(s) {
		switch {
		case pi < len(p) && (p[pi] == '?' || p[pi] == s[si]):
			pi++
			si++
		case pi < len(p) && p[pi] == '*':
			star = pi
			match = si
			pi++
		case star >= 0:
			pi = star + 1
			match++
			si = match
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

// --- Batched remote exists(resolve=true) ---

type remoteToolEnvelope struct {
	ExitCode int                        `json:"exitCode"`
	Message  string                     `json:"message"`
	Data     map[string]json.RawMessage `json:"data"`
}

func parseRemoteToolEnvelope(res remoteMCPResult) (remoteToolEnvelope, error) {
	var raw []byte
	if len(res.StructuredContent) > 0 {
		raw = bytes.TrimSpace(res.StructuredContent)
	} else {
		for _, item := range res.Content {
			if item["type"] != "text" {
				continue
			}
			text, ok := item["text"].(string)
			if !ok {
				continue
			}
			trimmed := strings.TrimSpace(text)
			if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
				raw = []byte(trimmed)
				break
			}
		}
	}
	if len(raw) == 0 {
		return remoteToolEnvelope{}, errors.New("remote server returned no JSON answer")
	}
	var env remoteToolEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return remoteToolEnvelope{}, fmt.Errorf("remote server returned unreadable JSON: %w", err)
	}
	return env, nil
}

type remoteExistsEntry struct {
	Path   string `json:"path"`
	Exists *bool  `json:"exists"`
	Kind   string `json:"kind"`
	Final  string `json:"finalPath"`
	Reason string `json:"reason"`
}

func fetchRemoteExistsResolved(ctx context.Context, host remoteHost, pool *remoteMCPPool, op string, queryPaths []string) (map[string]remoteExistsEntry, bool, error) {
	if len(queryPaths) == 0 {
		return map[string]remoteExistsEntry{}, false, nil
	}
	pathsJSON, err := json.Marshal(queryPaths)
	if err != nil {
		return nil, false, remoteGuardFailClosed(host, op, err.Error(), err)
	}
	args := map[string]json.RawMessage{
		"paths":   pathsJSON,
		"resolve": json.RawMessage("true"),
	}
	res, cerr := pool.callTool(ctx, host.Name, "exists", args, true)
	if cerr != nil {
		return nil, false, remoteGuardFailClosed(host, op, cerr.Error(), cerr)
	}
	env, perr := parseRemoteToolEnvelope(res)
	if perr != nil {
		return nil, false, remoteGuardFailClosed(host, op, perr.Error(), perr)
	}
	partial := false
	if env.ExitCode != 0 {
		detail := strings.TrimSpace(env.Message)
		if detail == "" {
			detail = fmt.Sprintf("remote exists probe exited with code %d", env.ExitCode)
		}
		// exists exits 11 with "exists incomplete: ..." when one or more paths
		// could not be stat'd (for example an empty optical drive root). Keep
		// parsing data.paths so resolveFromExistsAnswers can tolerate only
		// unreadable readOnly drive roots while failing closed on everything else.
		if env.ExitCode != 11 || !strings.HasPrefix(strings.ToLower(detail), "exists incomplete:") {
			return nil, false, remoteGuardFailClosed(host, op, detail, nil)
		}
		partial = true
	} else if res.IsError {
		detail := strings.TrimSpace(env.Message)
		if detail == "" {
			detail = "remote exists probe reported an error"
		}
		return nil, false, remoteGuardFailClosed(host, op, detail, nil)
	}
	rawPaths, ok := env.Data["paths"]
	if !ok {
		return nil, false, remoteGuardFailClosed(host, op, "remote exists response omitted data.paths", nil)
	}
	var entries []remoteExistsEntry
	if err := json.Unmarshal(rawPaths, &entries); err != nil {
		return nil, false, remoteGuardFailClosed(host, op, "remote exists response contained invalid data.paths", err)
	}
	if len(entries) != len(queryPaths) {
		return nil, false, remoteGuardFailClosed(host, op, fmt.Sprintf("remote exists response returned %d entries for %d queried paths", len(entries), len(queryPaths)), nil)
	}
	byKey := make(map[string]remoteExistsEntry, len(entries))
	for i, q := range queryPaths {
		byKey[strings.ToLower(q)] = entries[i]
	}
	return byKey, partial, nil
}

type ancestorProbe struct {
	query string
	tail  []string
}

func buildAncestorProbes(p remoteLexicalPath) []ancestorProbe {
	if p.kind == remotePathDeviceOther {
		return []ancestorProbe{{query: p.raw}}
	}
	leadingDotDots := 0
	if p.kind == remotePathRelative {
		for leadingDotDots < len(p.staticSegs) && p.staticSegs[leadingDotDots] == ".." {
			leadingDotDots++
		}
	}
	probes := make([]ancestorProbe, 0, len(p.staticSegs)-leadingDotDots+1)
	for k := len(p.staticSegs); k >= leadingDotDots; k-- {
		if p.kind == remotePathRelative && leadingDotDots > 0 && k == 0 {
			break
		}
		var tail []string
		if k < len(p.staticSegs) {
			tail = make([]string, len(p.staticSegs)-k)
			copy(tail, p.staticSegs[k:])
		}
		probes = append(probes, ancestorProbe{
			query: formatRemoteStaticPath(p.kind, p.root, p.staticSegs[:k]),
			tail:  tail,
		})
	}
	return probes
}

func resolveFromExistsAnswers(
	host remoteHost,
	op string,
	displayPath string,
	parsed remoteLexicalPath,
	ancestors []ancestorProbe,
	answers map[string]remoteExistsEntry,
	isReadOnly bool,
	partial bool,
) (remoteLexicalPath, bool, error) {
	role := "target"
	if isReadOnly {
		role = "readOnly folder"
	}
	isReadOnlyDriveRoot := isReadOnly && parsed.kind == remotePathDriveAbs && len(parsed.staticSegs) == 0
	for _, anc := range ancestors {
		entry, ok := answers[strings.ToLower(anc.query)]
		if !ok {
			return remoteLexicalPath{}, false, remoteGuardFailClosed(host, op, fmt.Sprintf("remote exists omitted %q for %s %q", anc.query, role, displayPath), nil)
		}
		if entry.Kind == "unknown" || entry.Exists == nil || strings.TrimSpace(entry.Reason) != "" {
			if isReadOnlyDriveRoot && partial && entry.Kind == "unknown" && entry.Exists == nil && strings.TrimSpace(entry.Reason) != "" && !strings.Contains(strings.ToLower(entry.Reason), "access is denied") {
				return remoteLexicalPath{}, false, nil
			}
			detail := strings.TrimSpace(entry.Reason)
			if detail == "" {
				detail = fmt.Sprintf("remote exists returned unknown status for %q", anc.query)
			}
			return remoteLexicalPath{}, false, remoteGuardFailClosed(host, op, fmt.Sprintf("cannot verify %s %q (%s)", role, displayPath, detail), nil)
		}
		if !*entry.Exists {
			continue
		}
		if entry.Kind == "link" {
			return remoteLexicalPath{}, false, remoteGuardFailClosed(host, op, fmt.Sprintf("%s %q hits dangling or unresolvable link %q", role, displayPath, anc.query), nil)
		}
		if strings.TrimSpace(entry.Final) == "" {
			return remoteLexicalPath{}, false, remoteGuardFailClosed(host, op, fmt.Sprintf("remote exists returned no finalPath for existing %s %q (%q)", role, displayPath, anc.query), nil)
		}
		finalParsed := parseRemoteLexicalPath(entry.Final, false)
		if !finalParsed.isAbsolute() {
			return remoteLexicalPath{}, false, remoteGuardFailClosed(host, op, fmt.Sprintf("remote exists returned non-absolute finalPath %q for %s %q", entry.Final, role, displayPath), nil)
		}
		if len(anc.tail) > 0 {
			finalParsed.staticSegs = append(finalParsed.staticSegs, anc.tail...)
		}
		return finalParsed, true, nil
	}
	return remoteLexicalPath{}, false, nil
}

// --- Lexical Windows path canonicalization ---

type remotePathKind uint8

const (
	remotePathInvalid remotePathKind = iota
	remotePathDriveAbs
	remotePathUNCAbs
	remotePathVolumeGUIDAbs
	remotePathRelative
	remotePathDriveRel
	remotePathRootedRel
	remotePathDeviceOther
)

type remoteLexicalPath struct {
	raw            string
	kind           remotePathKind
	root           string
	staticSegs     []string
	wildSegs       []string
	unsafeWildTail bool
	err            error
}

func (p remoteLexicalPath) isAbsolute() bool {
	return p.kind == remotePathDriveAbs || p.kind == remotePathUNCAbs || p.kind == remotePathVolumeGUIDAbs
}

func (p remoteLexicalPath) canonicalStatic() string {
	return formatRemoteStaticPath(p.kind, p.root, p.staticSegs)
}

func (p remoteLexicalPath) canonicalWithWild() string {
	base := p.canonicalStatic()
	if len(p.wildSegs) == 0 {
		return base
	}
	tail := strings.Join(p.wildSegs, `\`)
	if base == "" || base == "." {
		return tail
	}
	if strings.HasSuffix(base, `\`) {
		return base + tail
	}
	return base + `\` + tail
}

func formatRemoteStaticPath(kind remotePathKind, root string, segs []string) string {
	switch kind {
	case remotePathDriveAbs, remotePathVolumeGUIDAbs:
		if len(segs) == 0 {
			return root
		}
		return root + strings.Join(segs, `\`)
	case remotePathUNCAbs:
		if len(segs) == 0 {
			return root + `\`
		}
		return root + `\` + strings.Join(segs, `\`)
	case remotePathDriveRel:
		if len(segs) == 0 {
			return root
		}
		return root + strings.Join(segs, `\`)
	case remotePathRootedRel:
		if len(segs) == 0 {
			return `\`
		}
		return `\` + strings.Join(segs, `\`)
	case remotePathRelative:
		if len(segs) == 0 {
			return "."
		}
		return strings.Join(segs, `\`)
	default:
		return root
	}
}

// normalizeRemoteReadOnlyEntry treats a bare Windows drive-letter readOnly
// entry (e.g. "D:" or "d:", matching fleet catalogs) as the drive root "D:\".
// Drive-relative paths with a subpath (e.g. "D:work") and target paths are
// left unchanged.
func normalizeRemoteReadOnlyEntry(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 2 && isASCIIAlpha(trimmed[0]) && trimmed[1] == ':' {
		return trimmed + `\`
	}
	return raw
}

func parseRemoteLexicalPath(raw string, wildcard bool) remoteLexicalPath {
	out := remoteLexicalPath{raw: raw}
	if strings.TrimSpace(raw) == "" {
		out.err = errors.New("path is empty")
		return out
	}
	if hasControlChar(raw) {
		out.err = errors.New("path contains control characters")
		return out
	}

	s := strings.ReplaceAll(raw, "/", `\`)
	lower := strings.ToLower(s)

	// Strip device-namespace prefixes before collapsing slashes.
	switch {
	case strings.HasPrefix(lower, `\\?\unc\`) || strings.HasPrefix(lower, `\\.\unc\`):
		rest := strings.TrimLeft(s[len(`\\?\unc\`):], `\`)
		s = `\\` + rest
		lower = strings.ToLower(s)
	case strings.HasPrefix(lower, `\\?\volume{`):
		closeIdx := strings.IndexByte(s, '}')
		if closeIdx < 0 {
			out.err = errors.New("malformed volume GUID path")
			return out
		}
		prefix := s[:closeIdx+1]
		if wildcard && hasRemoteWildcard(prefix) {
			out.unsafeWildTail = true
		}
		rest := collapseBackslashes(s[closeIdx+1:])
		out.kind = remotePathVolumeGUIDAbs
		out.root = prefix + `\`
		return parseRemoteSegments(out, rest, wildcard)
	case strings.HasPrefix(lower, `\\?\`) || strings.HasPrefix(lower, `\\.\`):
		rest := s[4:]
		if len(rest) >= 2 && isASCIIAlpha(rest[0]) && rest[1] == ':' && (len(rest) == 2 || rest[2] == '\\') {
			s = rest
			if len(s) == 2 {
				s += `\`
			}
		} else {
			out.kind = remotePathDeviceOther
			out.root = s
			return out
		}
	}

	var rest string
	if strings.HasPrefix(s, `\\`) {
		collapsed := `\\` + collapseBackslashes(strings.TrimLeft(s[2:], `\`))
		serverAndRest := collapsed[2:]
		server, afterServer, hasShare := strings.Cut(serverAndRest, `\`)
		if !hasShare || server == "" {
			out.err = errors.New("incomplete UNC path (missing share name)")
			return out
		}
		share, tail, _ := strings.Cut(afterServer, `\`)
		if share == "" {
			out.err = errors.New("incomplete UNC path (missing share name)")
			return out
		}
		if wildcard && (hasRemoteWildcard(server) || hasRemoteWildcard(share)) {
			out.unsafeWildTail = true
		}
		out.kind = remotePathUNCAbs
		out.root = `\\` + server + `\` + share
		rest = tail
	} else {
		collapsed := collapseBackslashes(s)
		switch {
		case len(collapsed) >= 3 && isASCIIAlpha(collapsed[0]) && collapsed[1] == ':' && collapsed[2] == '\\':
			out.kind = remotePathDriveAbs
			out.root = strings.ToUpper(collapsed[:1]) + `:\`
			rest = collapsed[3:]
		case len(collapsed) >= 2 && isASCIIAlpha(collapsed[0]) && collapsed[1] == ':':
			out.kind = remotePathDriveRel
			out.root = strings.ToUpper(collapsed[:1]) + ":"
			rest = collapsed[2:]
		case strings.HasPrefix(collapsed, `\`):
			out.kind = remotePathRootedRel
			out.root = `\`
			rest = collapsed[1:]
		default:
			out.kind = remotePathRelative
			rest = collapsed
		}
	}

	return parseRemoteSegments(out, rest, wildcard)
}

func parseRemoteSegments(out remoteLexicalPath, rest string, wildcard bool) remoteLexicalPath {
	rawSegs := strings.Split(rest, `\`)
	inWild := false
	for _, seg := range rawSegs {
		if seg == "" {
			continue
		}
		if !inWild {
			if seg == "." {
				continue
			}
			if seg == ".." {
				if len(out.staticSegs) > 0 && out.staticSegs[len(out.staticSegs)-1] != ".." {
					out.staticSegs = out.staticSegs[:len(out.staticSegs)-1]
				} else if out.kind == remotePathRelative || out.kind == remotePathDriveRel {
					out.staticSegs = append(out.staticSegs, "..")
				}
				continue
			}
			if wildcard && hasRemoteWildcard(seg) {
				inWild = true
				normSeg := normalizeRemoteSegment(seg, true)
				if normSeg == "" {
					out.kind = remotePathInvalid
					out.err = fmt.Errorf("invalid path segment %q", seg)
					return out
				}
				out.wildSegs = append(out.wildSegs, normSeg)
				continue
			}
			normSeg := normalizeRemoteSegment(seg, false)
			if normSeg == "" {
				// Bare stream syntax like ":stream" refers to the parent folder itself.
				if strings.HasPrefix(seg, ":") {
					continue
				}
				out.kind = remotePathInvalid
				out.err = fmt.Errorf("invalid path segment %q", seg)
				return out
			}
			out.staticSegs = append(out.staticSegs, normSeg)
			continue
		}

		// After the first wildcard segment, '.' is dropped and '..' fails closed.
		if seg == "." {
			continue
		}
		if seg == ".." {
			out.unsafeWildTail = true
			out.wildSegs = append(out.wildSegs, seg)
			continue
		}
		normSeg := normalizeRemoteSegment(seg, true)
		if normSeg == "" {
			if strings.HasPrefix(seg, ":") {
				continue
			}
			out.kind = remotePathInvalid
			out.err = fmt.Errorf("invalid path segment %q", seg)
			return out
		}
		out.wildSegs = append(out.wildSegs, normSeg)
	}
	return out
}

// normalizeRemoteSegment strips an NTFS alternate data stream suffix and
// trailing dots/spaces (both ignored by Windows name resolution).
func normalizeRemoteSegment(seg string, keepWild bool) string {
	if i := strings.IndexByte(seg, ':'); i >= 0 {
		seg = seg[:i]
	}
	seg = strings.TrimRight(seg, ". ")
	if !keepWild && seg == "." {
		return ""
	}
	return seg
}

func collapseBackslashes(s string) string {
	if !strings.Contains(s, `\\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	prevSlash := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			if prevSlash {
				continue
			}
			prevSlash = true
		} else {
			prevSlash = false
		}
		b.WriteByte(c)
	}
	return b.String()
}

func isASCIIAlpha(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func hasRemoteWildcard(s string) bool {
	return strings.ContainsAny(s, "*?")
}

func remoteWindowsBase(p string) string {
	parsed := parseRemoteLexicalPath(p, false)
	if parsed.kind == remotePathInvalid || parsed.kind == remotePathDeviceOther {
		return ""
	}
	if len(parsed.staticSegs) == 0 {
		return ""
	}
	last := parsed.staticSegs[len(parsed.staticSegs)-1]
	if last == "." || last == ".." {
		return ""
	}
	return last
}

func joinRemoteWindowsPath(dir, name string) string {
	if dir == "" {
		return name
	}
	if strings.HasSuffix(dir, `\`) || strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return dir + `\` + name
}
