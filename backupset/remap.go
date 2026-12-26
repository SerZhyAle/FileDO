package backupset

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"filedo/backupzip"
	"filedo/fsx"
)

// PrefixMap rewrites items matching From (case-insensitive, component boundary)
// onto To.
type PrefixMap struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// RemapOptions configures cross-machine destination mapping for ResolveTargets.
// Precedence per item is PrefixMaps (longest matching prefix), then UserProfile
// (or RemapUser defaulting to current %USERPROFILE%), then DriveMap.
type RemapOptions struct {
	// UserProfile accepts a full absolute profile directory or a bare username
	// resolved beside the current user's profile parent directory.
	UserProfile string
	// RemapUser enables user-profile remapping using the current %USERPROFILE%
	// when UserProfile is empty (for a bare --remap-user flag).
	RemapUser bool
	// DriveMap maps source drive letters (e.g. "C" or "C:") to target drive
	// letters (e.g. "D" or "D:").
	DriveMap map[string]string
	// PrefixMaps holds --remap <from>=<to> rules; case-insensitive longest
	// prefix match wins.
	PrefixMaps []PrefixMap
}

// ResolvedItem describes where one manifest slot restores on this machine.
type ResolvedItem struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	OriginalPath string `json:"originalPath"`
	TargetPath   string `json:"targetPath"`
	Remapped     bool   `json:"remapped"`
	Reason       string `json:"reason"`
	Files        int64  `json:"files"`
	Bytes        int64  `json:"bytes"`
}

type normalizedPrefixRule struct {
	rawFrom  string
	rawTo    string
	fromComp []string
	cleanTo  string
}

type compiledRemap struct {
	prefixes      []normalizedPrefixRule
	targetProfile string
	drives        map[string]string // uppercase letter -> uppercase letter
}

// ResolveTargets resolves every item in manifest against opts and refuses
// unsafe destinations (empty, relative, drive/share roots, path traversal, or
// two items collapsing onto overlapping target paths).
func ResolveTargets(manifest *Manifest, opts RemapOptions) ([]ResolvedItem, error) {
	if manifest == nil {
		return nil, fmt.Errorf("%w: manifest is nil", ErrBadManifest)
	}
	if err := manifest.Validate(); err != nil {
		return nil, err
	}
	return resolveManifestItems(manifest, manifest.Items, opts)
}

func resolveManifestItems(manifest *Manifest, items []ManifestItem, opts RemapOptions) ([]ResolvedItem, error) {
	comp, err := compileRemapOptions(opts)
	if err != nil {
		return nil, err
	}

	out := make([]ResolvedItem, len(items))
	normTargets := make([]string, len(items))

	for i, it := range items {
		target, remapped, reason, err := resolveOneItem(manifest, it, comp)
		if err != nil {
			return nil, fmt.Errorf("item %s: %w", it.ID, err)
		}
		if err := validateTargetPath(target); err != nil {
			return nil, fmt.Errorf("item %s: %w", it.ID, err)
		}
		out[i] = ResolvedItem{
			ID:           it.ID,
			Kind:         it.Kind,
			OriginalPath: it.OriginalPath,
			TargetPath:   target,
			Remapped:     remapped,
			Reason:       reason,
			Files:        it.Files,
			Bytes:        it.Bytes,
		}
		normTargets[i] = normalizeAbsSlash(target)
	}

	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if normTargets[i] == normTargets[j] {
				return nil, fmt.Errorf("items %s and %s collapse onto the same target %q", out[i].ID, out[j].ID, out[i].TargetPath)
			}
			if absMatchesSubtree(normTargets[i], normTargets[j]) || absMatchesSubtree(normTargets[j], normTargets[i]) {
				return nil, fmt.Errorf("items %s (%q) and %s (%q) overlap at target", out[i].ID, out[i].TargetPath, out[j].ID, out[j].TargetPath)
			}
		}
	}

	return out, nil
}

func compileRemapOptions(opts RemapOptions) (*compiledRemap, error) {
	c := &compiledRemap{
		drives: make(map[string]string, len(opts.DriveMap)),
	}

	if opts.UserProfile != "" || opts.RemapUser {
		prof, err := resolveTargetUserProfile(opts.UserProfile)
		if err != nil {
			return nil, err
		}
		c.targetProfile = prof
	}

	// Sort map keys so validation errors are deterministic.
	driveKeys := make([]string, 0, len(opts.DriveMap))
	for k := range opts.DriveMap {
		driveKeys = append(driveKeys, k)
	}
	sort.Strings(driveKeys)
	for _, rawFrom := range driveKeys {
		rawTo := opts.DriveMap[rawFrom]
		src, err := parseDriveLetter(rawFrom)
		if err != nil {
			return nil, fmt.Errorf("invalid drive remap source %q: %w", rawFrom, err)
		}
		dst, err := parseDriveLetter(rawTo)
		if err != nil {
			return nil, fmt.Errorf("invalid drive remap target %q: %w", rawTo, err)
		}
		if prev, exists := c.drives[src]; exists && prev != dst {
			return nil, fmt.Errorf("conflicting drive remap for %s: (%s and %s)", src, prev, dst)
		}
		c.drives[src] = dst
	}

	seenPrefix := make(map[string]string, len(opts.PrefixMaps))
	for i, pm := range opts.PrefixMaps {
		rawFrom := strings.TrimSpace(pm.From)
		rawTo := strings.TrimSpace(pm.To)
		if rawFrom == "" || rawTo == "" {
			return nil, fmt.Errorf("prefix remap %d cannot have an empty source or target", i+1)
		}
		if hasTraversalSegment(rawFrom) {
			return nil, fmt.Errorf("prefix remap %d source %q contains path traversal", i+1, pm.From)
		}
		if hasTraversalSegment(rawTo) {
			return nil, fmt.Errorf("prefix remap %d target %q contains path traversal", i+1, pm.To)
		}
		cleanFrom, err := cleanFullAbsWindowsPath(rawFrom)
		if err != nil {
			return nil, fmt.Errorf("prefix remap %d source %q: %w", i+1, pm.From, err)
		}
		cleanTo, err := cleanFullAbsWindowsPath(rawTo)
		if err != nil {
			return nil, fmt.Errorf("prefix remap %d target %q: %w", i+1, pm.To, err)
		}
		normFromKey := normalizeAbsSlash(cleanFrom)
		normToKey := normalizeAbsSlash(cleanTo)
		if prev, exists := seenPrefix[normFromKey]; exists {
			if prev != normToKey {
				return nil, fmt.Errorf("conflicting prefix remap rules for %q", pm.From)
			}
			continue
		}
		seenPrefix[normFromKey] = normToKey
		c.prefixes = append(c.prefixes, normalizedPrefixRule{
			rawFrom:  cleanFrom,
			rawTo:    cleanTo,
			fromComp: splitWindowsComponents(cleanFrom),
			cleanTo:  cleanTo,
		})
	}
	// Longest prefix wins (by component count, then normalized string length).
	sort.SliceStable(c.prefixes, func(i, j int) bool {
		if len(c.prefixes[i].fromComp) != len(c.prefixes[j].fromComp) {
			return len(c.prefixes[i].fromComp) > len(c.prefixes[j].fromComp)
		}
		return len(normalizeAbsSlash(c.prefixes[i].rawFrom)) > len(normalizeAbsSlash(c.prefixes[j].rawFrom))
	})

	return c, nil
}

func resolveOneItem(manifest *Manifest, it ManifestItem, comp *compiledRemap) (target string, remapped bool, reason string, err error) {
	origRaw := strings.TrimSpace(it.OriginalPath)
	if origRaw == "" {
		return "", false, "", errors.New("original path is empty")
	}
	if hasTraversalSegment(origRaw) {
		return "", false, "", fmt.Errorf("original path %q contains path traversal", it.OriginalPath)
	}
	cleanOrig, err := cleanFullAbsWindowsPath(origRaw)
	if err != nil {
		return "", false, "", fmt.Errorf("original path %q: %w", it.OriginalPath, err)
	}

	// 1. Longest case-insensitive prefix map wins.
	origComp := splitWindowsComponents(cleanOrig)
	for _, rule := range comp.prefixes {
		if rest, ok := matchComponentsPrefix(origComp, rule.fromComp); ok {
			mapped := joinWindowsBase(rule.cleanTo, rest)
			return mapped, true, fmt.Sprintf("prefix %s -> %s", rule.rawFrom, rule.rawTo), nil
		}
	}

	// 2. User-profile remap (portable variable tokens first, then SourceUserProfile).
	if comp.targetProfile != "" {
		if mapped, ok, merr := applyUserProfileRemap(it.PortablePath, cleanOrig, manifest.SourceUserProfile, comp.targetProfile); merr != nil {
			return "", false, "", merr
		} else if ok {
			return mapped, true, fmt.Sprintf("user profile -> %s", comp.targetProfile), nil
		}
	}

	// 3. Drive-letter remap.
	if len(comp.drives) > 0 {
		stripped := stripExtendedSlashPrefix(toSlash(cleanOrig))
		if len(stripped) >= 2 && isASCIIAlpha(stripped[0]) && stripped[1] == ':' {
			srcDrive := strings.ToUpper(stripped[:1])
			if dstDrive, ok := comp.drives[srcDrive]; ok {
				mapped := dstDrive + cleanOrig[driveLetterOffset(cleanOrig)+1:]
				return mapped, true, fmt.Sprintf("drive %s: -> %s:", srcDrive, dstDrive), nil
			}
		}
	}

	return cleanOrig, false, "original", nil
}

func driveLetterOffset(p string) int {
	if strings.HasPrefix(p, `\\?\`) && len(p) >= 6 && isASCIIAlpha(p[4]) && p[5] == ':' {
		return 4
	}
	return 0
}

func applyUserProfileRemap(portable, cleanOrig, sourceProfile, targetProfile string) (string, bool, error) {
	p := strings.TrimSpace(portable)
	if p != "" {
		for _, tok := range []struct {
			name   string
			subDir []string
		}{
			{"{LOCALAPPDATA}", []string{"AppData", "Local"}},
			{"{APPDATA}", []string{"AppData", "Roaming"}},
			{"{USERPROFILE}", nil},
		} {
			if rest, ok := matchPortableToken(p, tok.name); ok {
				if hasTraversalSegment(rest) {
					return "", false, fmt.Errorf("portable path %q contains path traversal", portable)
				}
				base := targetProfile
				if len(tok.subDir) > 0 {
					parts := append([]string{base}, tok.subDir...)
					base = filepath.Join(parts...)
				}
				if rest == "" {
					return base, true, nil
				}
				return joinWindowsBase(base, splitRelativeSegments(rest)), true, nil
			}
		}
	}

	srcProf := strings.TrimSpace(sourceProfile)
	if srcProf == "" {
		return "", false, nil
	}
	if hasTraversalSegment(srcProf) {
		return "", false, fmt.Errorf("manifest sourceUserProfile %q contains path traversal", sourceProfile)
	}
	cleanSrcProf, err := cleanFullAbsWindowsPath(srcProf)
	if err != nil {
		return "", false, fmt.Errorf("manifest sourceUserProfile %q: %w", sourceProfile, err)
	}
	if rest, ok := matchComponentsPrefix(splitWindowsComponents(cleanOrig), splitWindowsComponents(cleanSrcProf)); ok {
		return joinWindowsBase(targetProfile, rest), true, nil
	}
	return "", false, nil
}

func matchPortableToken(portable, token string) (rest string, ok bool) {
	if len(portable) < len(token) || !strings.EqualFold(portable[:len(token)], token) {
		return "", false
	}
	tail := portable[len(token):]
	if tail == "" {
		return "", true
	}
	if tail[0] != '\\' && tail[0] != '/' {
		return "", false
	}
	return tail[1:], true
}

func resolveTargetUserProfile(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		cur := strings.TrimSpace(os.Getenv("USERPROFILE"))
		if cur == "" {
			return "", errors.New("cannot remap user profile: USERPROFILE is not set")
		}
		if hasTraversalSegment(cur) {
			return "", fmt.Errorf("USERPROFILE %q contains path traversal", cur)
		}
		cleanCur, err := cleanFullAbsWindowsPath(cur)
		if err != nil {
			return "", fmt.Errorf("USERPROFILE %q: %w", cur, err)
		}
		if err := validateTargetPath(cleanCur); err != nil {
			return "", fmt.Errorf("USERPROFILE %q: %w", cur, err)
		}
		return cleanCur, nil
	}

	// Full profile path when it contains a separator or drive colon.
	if strings.ContainsAny(trimmed, `/\:`) {
		if hasTraversalSegment(trimmed) {
			return "", fmt.Errorf("user profile %q contains path traversal", raw)
		}
		cleanProf, err := cleanFullAbsWindowsPath(trimmed)
		if err != nil {
			return "", fmt.Errorf("user profile %q: %w", raw, err)
		}
		if err := validateTargetPath(cleanProf); err != nil {
			return "", fmt.Errorf("user profile %q: %w", raw, err)
		}
		return cleanProf, nil
	}

	// Bare username resolved beside the current user's profile parent directory.
	if err := backupzip.CheckName(trimmed); err != nil {
		return "", fmt.Errorf("invalid user name %q: %w", raw, err)
	}
	cur := strings.TrimSpace(os.Getenv("USERPROFILE"))
	if cur == "" {
		return "", fmt.Errorf("cannot resolve user name %q: USERPROFILE is not set", raw)
	}
	if hasTraversalSegment(cur) {
		return "", fmt.Errorf("USERPROFILE %q contains path traversal", cur)
	}
	cleanCur, err := cleanFullAbsWindowsPath(cur)
	if err != nil {
		return "", fmt.Errorf("USERPROFILE %q: %w", cur, err)
	}
	parent := filepath.Dir(cleanCur)
	if strings.EqualFold(parent, cleanCur) {
		return "", fmt.Errorf("cannot resolve user name %q beside USERPROFILE %q", raw, cleanCur)
	}
	resolved := filepath.Join(parent, trimmed)
	if err := validateTargetPath(resolved); err != nil {
		return "", fmt.Errorf("user profile %q: %w", resolved, err)
	}
	return resolved, nil
}

func parseDriveLetter(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	switch len(s) {
	case 1:
		if isASCIIAlpha(s[0]) {
			return strings.ToUpper(s), nil
		}
	case 2:
		if isASCIIAlpha(s[0]) && s[1] == ':' {
			return strings.ToUpper(s[:1]), nil
		}
	case 3:
		if isASCIIAlpha(s[0]) && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
			return strings.ToUpper(s[:1]), nil
		}
	}
	return "", errors.New("expected a drive letter such as C or C:")
}

func hasTraversalSegment(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isFullAbsWindowsPath(sl string) bool {
	s := stripExtendedSlashPrefix(sl)
	if strings.HasPrefix(s, "//") {
		rest := strings.TrimLeft(s[2:], "/")
		return rest != ""
	}
	if len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && s[2] == '/' {
		return true
	}
	if len(s) == 2 && isASCIIAlpha(s[0]) && s[1] == ':' {
		return true
	}
	return false
}

func cleanFullAbsWindowsPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("target path is empty")
	}
	if hasTraversalSegment(trimmed) {
		return "", errors.New("path contains '..' traversal")
	}
	sl := toSlash(trimmed)
	if !isFullAbsWindowsPath(sl) {
		return "", fmt.Errorf("path %q must be absolute", raw)
	}
	if isDriveRootSpelling(trimmed) {
		return strings.ToUpper(trimmed[:1]) + `:\`, nil
	}
	if fsx.LiteralOnly(trimmed) {
		// Keep literal \\?\ spelling when a component ends in a dot or space.
		cleaned := strings.ReplaceAll(trimmed, `/`, `\`)
		return strings.TrimRight(cleaned, `\`), nil
	}
	// Strip extended prefix for ordinary names so comparison and display match.
	if strings.HasPrefix(sl, "//?/") {
		sl = stripExtendedSlashPrefix(sl)
	}
	if strings.HasPrefix(sl, "//") {
		rest := strings.TrimLeft(sl[2:], "/")
		parts := splitRelativeSegments(rest)
		return `\\` + strings.Join(parts, `\`), nil
	}
	drive := strings.ToUpper(sl[:1]) + `:`
	rest := splitRelativeSegments(sl[2:])
	if len(rest) == 0 {
		return drive + `\`, nil
	}
	return drive + `\` + strings.Join(rest, `\`), nil
}

func validateTargetPath(target string) error {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return errors.New("target path is empty")
	}
	if hasTraversalSegment(trimmed) {
		return fmt.Errorf("target path %q contains path traversal", target)
	}
	sl := toSlash(trimmed)
	if !isFullAbsWindowsPath(sl) {
		return fmt.Errorf("target path %q must be absolute", target)
	}
	stripped := stripExtendedSlashPrefix(sl)
	if len(stripped) == 2 && isASCIIAlpha(stripped[0]) && stripped[1] == ':' {
		return fmt.Errorf("target path %q is a drive root; refusing - name a folder for it with --remap", target)
	}
	if len(stripped) >= 3 && isASCIIAlpha(stripped[0]) && stripped[1] == ':' && stripped[2] == '/' {
		if len(splitRelativeSegments(stripped[3:])) == 0 {
			return fmt.Errorf("target path %q is a drive root; refusing - name a folder for it with --remap", target)
		}
	}
	if strings.HasPrefix(stripped, "//") {
		parts := splitRelativeSegments(strings.TrimLeft(stripped[2:], "/"))
		if len(parts) <= 2 {
			return fmt.Errorf("target path %q is a network share root; refusing - name a folder for it with --remap", target)
		}
	}
	return nil
}

func splitWindowsComponents(cleanAbs string) []string {
	sl := stripExtendedSlashPrefix(toSlash(cleanAbs))
	if strings.HasPrefix(sl, "//") {
		parts := splitRelativeSegments(strings.TrimLeft(sl[2:], "/"))
		if len(parts) == 0 {
			return nil
		}
		out := make([]string, 0, len(parts))
		out = append(out, "//"+parts[0])
		if len(parts) > 1 {
			out = append(out, parts[1:]...)
		}
		return out
	}
	if len(sl) >= 2 && isASCIIAlpha(sl[0]) && sl[1] == ':' {
		drive := strings.ToUpper(sl[:2])
		rest := splitRelativeSegments(sl[2:])
		return append([]string{drive}, rest...)
	}
	return splitRelativeSegments(sl)
}

func splitRelativeSegments(rel string) []string {
	raw := strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' })
	out := make([]string, 0, len(raw))
	for _, seg := range raw {
		if seg == "" || seg == "." {
			continue
		}
		out = append(out, seg)
	}
	return out
}

func matchComponentsPrefix(target, prefix []string) ([]string, bool) {
	if len(prefix) == 0 || len(target) < len(prefix) {
		return nil, false
	}
	for i := range prefix {
		if !strings.EqualFold(target[i], prefix[i]) {
			return nil, false
		}
	}
	return target[len(prefix):], true
}

func joinWindowsBase(base string, rest []string) string {
	if len(rest) == 0 {
		return base
	}
	joined := path.Join(append([]string{toSlash(base)}, rest...)...)
	if strings.HasPrefix(toSlash(base), "//") && !strings.HasPrefix(joined, "//") {
		joined = "/" + joined
	}
	if strings.HasPrefix(base, `\\?\`) {
		return strings.ReplaceAll(strings.TrimRight(base, `\`), `/`, `\`) + `\` + strings.Join(rest, `\`)
	}
	return filepath.FromSlash(joined)
}
