package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/term"

	"filedo/backupzip"
	"filedo/fdsec"
	"filedo/fsx"
)

// Verified archive-then-delete composite (FILEDO-0327):
//
//	filedo archive|pack <source>... [to <dir-or-file>] [level <0-9>]
//	       [gen <1-999> [stem <name>] | keep-days <1-999> [keep-monthly] [stem <name>]]
//	       [sec] [keep-zip] [p:<pw>|pf:<file>|pe:<VAR>|k:<keyfile>]
//	       [verify] [del|delete|wipe] [skip-links] [--allow-skipped-links-delete]
//	       [--yes|-y|y|--force|force|/y] [--permanent|--no-undo] [nohist|no_history] [-- <sources...>]
//
// Unlike `backup` (which stays focused on folder snapshots), `archive` packs
// single files, wildcard masks, multiple paths, and folder trees into one
// `.zip` or sealed `.fd-sec` container, runs mandatory read-back verification
// and dirty-source re-checks before deleting or wiping sources, and emits one
// unified machine-readable JSON result with archive path, counts, undo runId,
// and per-step status.

// archiveOptionWords are the boolean/keyword flags accepted by `archive`/`pack`.
// fdsec_redact.go reads the same map so history redaction stays aligned with
// the parser.
var archiveOptionWords = map[string]bool{
	"sec": true, "--sec": true,
	"keep-zip": true, "--keep-zip": true,
	"keep-monthly": true, "--keep-monthly": true,
	"skip-links": true, "--skip-links": true,
	"allow-skipped-links-delete": true, "--allow-skipped-links-delete": true,
	"verify": true, "--verify": true,
	"del": true, "delete": true, "--del": true, "--delete": true, "--delete-sources": true,
	"wipe": true, "--wipe": true, "--wipe-sources": true,
	"y": true, "-y": true, "--yes": true, "/y": true, "force": true, "--force": true,
	"--permanent": true, "--no-undo": true,
	"--hash": true, "-hash": true,
	"nohist": true, "no_history": true,
}

type archiveOpts struct {
	rawSources           []string
	to                   string
	haveTo               bool
	level                int
	gen                  int
	keepDays             int
	keepMonthly          bool
	stem                 string
	sec                  bool
	keepZip              bool
	verify               bool
	del                  bool
	wipe                 bool
	skipLinks            bool
	allowSkippedLinksDel bool
	yes                  bool
	permanent            bool
	hash                 bool
	cred                 credArg
	mtime                *time.Time // fixed entry time: a byte-reproducible zip
}

type archiveStepStatus struct {
	Step      string `json:"step"`
	Status    string `json:"status"`
	ElapsedMs int64  `json:"elapsedMs"`
	Message   string `json:"message,omitempty"`
}

type archiveSourceTarget struct {
	Raw          string
	Abs          string
	Base         string
	ArchiveRel   string
	IsDir        bool
	Size         int64
	ModTime      time.Time
	Mode         uint32
	FileCount    int64
	VolumeRoot   string
	FileSnap     fdsecSourceSnapshot
	TreeEntries  []backupzip.Entry
	TreeSnaps    map[string]fdsecSourceSnapshot
	SkippedLinks []string
}

type archiveDestPlan struct {
	defaultStem   string
	zipPath       string
	containerPath string
	finalPath     string
	gen           *backupGen
	keep          *backupKeep
}

// Test seams (nil in shipped code).
var (
	archiveBeforeVerify func(partialPath string)
	archiveBeforeDelete func(sources []archiveSourceTarget)
)

func archiveCredentialWord(t string, sourceMissing, sealed bool) bool {
	if !isCredentialToken(t) {
		return false
	}
	if strings.HasPrefix(t, "p:") {
		return fdsecCredentialToken(t)
	}
	driveShaped := len(t) >= 3 && t[1] == ':' && (t[2] == '\\' || t[2] == '/')
	if driveShaped && (sourceMissing || !sealed) {
		return false
	}
	return true
}

func parseArchiveArgs(args []string) (*archiveOpts, error) {
	return parseArchiveArgsMode(args, true)
}

func parseSelectArchiveActionArgs(args []string) (*archiveOpts, error) {
	return parseArchiveArgsMode(args, false)
}

func parseArchiveArgsMode(args []string, allowSources bool) (*archiveOpts, error) {
	o := &archiveOpts{level: -1}
	endOpts := false
	for i := 0; i < len(args); i++ {
		t := args[i]
		if !endOpts && t == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			if !allowSources {
				return nil, exitClassf(10, "select --then archive gets its files from select; unexpected argument %q (use 'to <path>' for destination)", t)
			}
			o.rawSources = append(o.rawSources, t)
			continue
		}
		lt := strings.ToLower(t)
		switch {
		case lt == "to" || lt == "--to":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "to needs a destination")
			}
			o.to, o.haveTo = args[i+1], true
			i++
		case lt == "level" || lt == "--level":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "level needs a number from 0 (store, no compression) to 9 (densest)")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 0 || n > 9 {
				return nil, exitClassf(10, "level takes a number from 0 (store, no compression) to 9 (densest)")
			}
			o.level = n
			i++
		case lt == "mtime" || lt == "--mtime":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "mtime needs a time such as 2026-01-01T00:00:00Z")
			}
			tm, err := time.Parse(time.RFC3339, args[i+1])
			if err != nil {
				return nil, exitClassf(10, "mtime takes an RFC 3339 time such as 2026-01-01T00:00:00Z, not %q", args[i+1])
			}
			tm = tm.UTC().Truncate(time.Second)
			o.mtime = &tm
			i++
		case lt == "gen" || lt == "--gen":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "gen needs the keep-count, a number from 1 to 999: filedo archive <source> gen 7")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 1 || n > backupGenMax {
				return nil, exitClassf(10, "gen takes the keep-count, a number from 1 to 999")
			}
			o.gen = n
			i++
		case lt == "keep-days" || lt == "--keep-days":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "keep-days needs the number of days from 1 to 999: filedo archive <source> keep-days 7")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 1 || n > backupGenMax {
				return nil, exitClassf(10, "keep-days takes a number of days from 1 to 999")
			}
			o.keepDays = n
			i++
		case lt == "stem" || lt == "--stem":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "stem needs a name: one file-name part")
			}
			if why := backupStemProblem(args[i+1]); why != "" {
				return nil, exitClassf(10, "the stem is one file-name part, and this one is refused: %s", why)
			}
			o.stem = args[i+1]
			i++
		case archiveOptionWords[lt]:
			switch lt {
			case "sec", "--sec":
				o.sec = true
			case "keep-zip", "--keep-zip":
				o.keepZip = true
			case "keep-monthly", "--keep-monthly":
				o.keepMonthly = true
			case "skip-links", "--skip-links":
				o.skipLinks = true
			case "allow-skipped-links-delete", "--allow-skipped-links-delete":
				o.allowSkippedLinksDel = true
			case "verify", "--verify":
				o.verify = true
			case "del", "delete", "--del", "--delete", "--delete-sources":
				o.del = true
			case "wipe", "--wipe", "--wipe-sources":
				o.wipe = true
			case "--permanent", "--no-undo":
				o.permanent = true
			case "--hash", "-hash":
				o.hash = true
			case "nohist", "no_history":
			default:
				o.yes = true
			}
		case archiveCredentialWord(t, allowSources && len(o.rawSources) == 0, o.sec):
			if o.cred.given() {
				return nil, exitClassf(10, "one password source only: p:, pf:, pe: or k:")
			}
			a, _ := credentialToken(t)
			o.cred = a
		case strings.HasPrefix(t, "-"):
			if allowSources {
				if _, serr := os.Lstat(t); serr == nil {
					o.rawSources = append(o.rawSources, t)
					continue
				}
			}
			return nil, exitClassf(10, "unknown option %q for archive (pass -- before a path starting with '-')", t)
		default:
			if !allowSources {
				return nil, exitClassf(10, "select --then archive gets its files from select; unexpected argument %q (use 'to <path>' for destination)", t)
			}
			o.rawSources = append(o.rawSources, t)
		}
	}
	if allowSources && len(o.rawSources) == 0 {
		return nil, exitClassf(10, "archive needs at least one file, pattern, or folder: filedo archive <source>... [to <dir-or-file>] [del|wipe]")
	}
	switch {
	case o.del && o.wipe:
		return nil, exitClassf(10, "del and wipe cannot be combined: choose Recycle Bin delete (del) or permanent overwrite wipe (wipe)")
	case o.permanent && o.wipe:
		return nil, exitClassf(10, "--permanent/--no-undo is for del (wipe is already permanent without Recycle Bin)")
	case o.permanent && !o.del:
		return nil, exitClassf(10, "--permanent/--no-undo requires del")
	case o.allowSkippedLinksDel && (!o.skipLinks || (!o.del && !o.wipe)):
		return nil, exitClassf(10, "--allow-skipped-links-delete requires skip-links together with del or wipe")
	case o.mtime != nil && o.sec:
		return nil, exitClassf(10, "mtime cannot be combined with sec: a sealed container is never byte-reproducible")
	case o.keepZip && !o.sec:
		return nil, exitClassf(10, "keep-zip keeps the zip a sealed archive was made from; it needs sec")
	case o.gen > 0 && o.keepDays > 0:
		return nil, exitClassf(10, "gen and keep-days cannot be combined: use either a numbered set (gen) or a dated retention set (keep-days)")
	case o.keepMonthly && o.keepDays == 0:
		return nil, exitClassf(10, "keep-monthly keeps the first archive of each month when keep-days retires older archives; it needs keep-days")
	case (o.gen > 0 || o.keepDays > 0) && o.keepZip:
		return nil, exitClassf(10, "keep-zip is not combined with gen or keep-days: a kept zip would stand outside the set and never be retired")
	case o.cred.given() && !o.sec:
		return nil, exitClassf(10, "a password seals the archive, which needs sec: filedo archive <source>... sec pe:<VAR>")
	}
	return o, nil
}

func handleArchiveCommand(args []string, hl *HistoryLogger) error {
	if tarGzEntryRequested(args) || (!isArchiveEntrySubcommand(args) && tarGzCreateRequested(args)) {
		return handleTarGzCommand(args, hl)
	}
	if gzExtractRequested(args) {
		return handleGzExtractCommand(args, hl)
	}
	if isArchiveEntrySubcommand(args) {
		return handleArchiveEntryCommand(args, hl)
	}
	o, err := parseArchiveArgs(args)
	target := ""
	if o != nil {
		target = summarizeTargetList(o.rawSources)
	}
	hl.SetCommand("archive", target, "archive")
	beginRun(runActs, "archive", target, append([]string{"archive"}, args...))
	if perr := refusePlanOutUnsupported("archive"); perr != nil {
		return perr
	}
	if isAtomicMode() {
		return refuseAtomicIrreversible("archive", "archive creation already stages writes via partial files and keeps verified archives on partial source deletion")
	}
	restoreModes, rmErr := applyPendingRunModes("archive")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	if o.del && !o.wipe && !o.permanent && envNoRecycle() {
		o.permanent = true
	}
	return runArchive(o, hl)
}

func archiveDeleteModeString(o *archiveOpts) string {
	switch {
	case o.wipe:
		return "wipe"
	case o.del && o.permanent:
		return "permanent"
	case o.del:
		return "recycle-bin"
	default:
		return "none"
	}
}

// archiveNoCreateWord explains `archive create <source> <zip>`: list, extract, add
// and test are words of the verb, but making an archive has none.
func archiveNoCreateWord(raw string, sources int) string {
	if sources > 1 && (strings.EqualFold(raw, "create") || strings.EqualFold(raw, "new")) {
		return fmt.Sprintf(" (there is no word %q: write filedo archive <source>.. to <file.zip>)", raw)
	}
	return ""
}

func expandArchiveSources(o *archiveOpts) ([]archiveSourceTarget, []string, error) {
	var sources []archiveSourceTarget
	var skippedTopLinks []string
	seen := make(map[string]struct{})

	var protection wipeProtection // read once for all of them
	for _, raw := range o.rawSources {
		norm, err := normalizeInspectTarget(raw)
		if err != nil {
			if listSkipItem(raw, err) {
				continue
			}
			return nil, nil, err
		}
		isPattern := fsx.HasMask(norm)
		var matched []string
		if isPattern {
			globbed, gerr := fsx.Glob(norm)
			if gerr != nil {
				return nil, nil, exitClassf(10, "invalid pattern %q: %v", raw, gerr)
			}
			if len(globbed) == 0 {
				return nil, nil, exitClassf(11, "no files matched pattern %q", raw)
			}
			sort.Strings(globbed)
			matched = globbed
		} else {
			matched = []string{norm}
		}

		for _, m := range matched {
			abs, aerr := fsx.Abs(m)
			if aerr != nil {
				abs = m
			}
			abs = filepath.Clean(abs)
			trimmed := trimTrailingSeparators(abs)

			// itemErr is one source's refusal: a list run (FILEDO-0413) lists
			// the item and goes on, any other run stops as before.
			var itemErr error
			info, serr := os.Lstat(trimmed)
			switch {
			case serr != nil:
				itemErr = preRunError(fmt.Errorf("the source %s cannot be read: %w%s", trimmed, serr, archiveNoCreateWord(raw, len(o.rawSources))))
			case isInspectReparseLink(trimmed, info):
				if o.del || o.wipe {
					itemErr = &jsonRefusalError{
						code:   12,
						reason: reasonProtectedTarget,
						err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", trimmed),
					}
				} else if isPattern && o.skipLinks {
					skippedTopLinks = append(skippedTopLinks, trimmed)
					continue
				} else {
					itemErr = backupSourceRefused("%s is a junction or a symbolic link: archive the folder or file it points to", trimmed)
				}
			}
			if itemErr == nil && (o.del || o.wipe) {
				itemErr = protection.checkUndoProtectedPath(trimmed)
			}
			if itemErr == nil && backupIsRoot(trimmed) {
				if isSystemVolumeRoot(trimmed) {
					itemErr = backupSourceRefused("%s is the drive Windows runs from: a whole system drive is not archived with archive - select specific folders or files", trimmed)
				} else {
					itemErr = backupSourceRefused("%s is the root of a drive or a share: use backup with root for whole volumes, or name specific folders/files", trimmed)
				}
			}
			if itemErr == nil && !info.IsDir() && !info.Mode().IsRegular() && info.Mode()&os.ModeIrregular == 0 {
				itemErr = backupSourceRefused("%s is neither an ordinary file nor a folder, and archive refuses it", trimmed)
			}
			if itemErr != nil {
				if listSkipItem(trimmed, itemErr) {
					continue
				}
				return nil, nil, itemErr
			}

			key := canonicalUndoKey(trimmed)
			if _, dup := seen[key]; dup {
				continue
			}
			dupIdentity := false
			for _, existing := range sources {
				if same, serr := sameFilePaths(existing.Abs, trimmed); serr == nil && same {
					dupIdentity = true
					break
				}
			}
			if dupIdentity {
				continue
			}
			seen[key] = struct{}{}

			volRoot, _ := volumeRootForUndoPath(trimmed)
			sources = append(sources, archiveSourceTarget{
				Raw:        raw,
				Abs:        trimmed,
				Base:       filepath.Base(trimmed),
				IsDir:      info.IsDir(),
				Size:       info.Size(),
				ModTime:    info.ModTime(),
				Mode:       uint32(info.Mode().Perm()),
				FileCount:  1,
				VolumeRoot: volRoot,
			})
		}
	}

	if len(sources) == 0 {
		if err := listSkipsOnly(0); err != nil {
			return nil, skippedTopLinks, err
		}
		return nil, skippedTopLinks, exitClassf(11, "no archivable files or folders matched")
	}

	// Collapse nested selections so a file or subfolder inside an already-selected
	// folder is never packed or deleted twice.
	sort.SliceStable(sources, func(i, j int) bool {
		if sources[i].IsDir != sources[j].IsDir {
			return sources[i].IsDir
		}
		return len(sources[i].Abs) < len(sources[j].Abs)
	})
	var collapsed []archiveSourceTarget
	for _, cand := range sources {
		insideParent := false
		for _, parent := range collapsed {
			if !parent.IsDir {
				continue
			}
			if within, werr := fsx.Within(cand.Abs, parent.Abs); werr == nil && within {
				insideParent = true
				break
			}
		}
		if !insideParent {
			collapsed = append(collapsed, cand)
		}
	}
	return collapsed, skippedTopLinks, nil
}

func commonArchiveAncestor(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	vol0 := filepath.VolumeName(paths[0])
	splitParts := make([][]string, len(paths))
	minLen := -1
	for i, p := range paths {
		if !strings.EqualFold(filepath.VolumeName(p), vol0) {
			return ""
		}
		trimmed := strings.TrimPrefix(p, vol0)
		trimmed = strings.TrimLeft(trimmed, `\/`)
		parts := splitNonEmpty(trimmed)
		splitParts[i] = parts
		if minLen < 0 || len(parts) < minLen {
			minLen = len(parts)
		}
	}
	var common []string
	for idx := 0; idx < minLen; idx++ {
		seg := splitParts[0][idx]
		match := true
		for i := 1; i < len(splitParts); i++ {
			if !strings.EqualFold(splitParts[i][idx], seg) {
				match = false
				break
			}
		}
		if !match {
			break
		}
		common = append(common, seg)
	}
	if len(common) == 0 {
		if vol0 != "" {
			return vol0 + `\`
		}
		return ""
	}
	if vol0 != "" {
		return vol0 + `\` + filepath.Join(common...)
	}
	return `\\` + filepath.Join(common...)
}

// archivePathParts splits an entry path, written with either separator, into its
// names. splitNonEmpty cuts at `\` only, so the separators are turned that way.
func archivePathParts(p string) []string {
	return splitNonEmpty(strings.ReplaceAll(p, "/", `\`))
}

func assignArchiveRelPaths(sources []archiveSourceTarget) error {
	if len(sources) == 1 && sources[0].IsDir {
		sources[0].ArchiveRel = ""
		return nil
	}

	baseCounts := make(map[string]int, len(sources))
	for _, s := range sources {
		baseCounts[strings.Map(unicode.ToUpper, s.Base)]++
	}

	var dirParents []string
	for _, s := range sources {
		dirParents = append(dirParents, filepath.Dir(s.Abs))
	}
	commonDir := commonArchiveAncestor(dirParents)

	used := make(map[string]bool, len(sources))
	for i := range sources {
		s := &sources[i]
		rel := s.Base
		if baseCounts[strings.Map(unicode.ToUpper, s.Base)] > 1 {
			if commonDir != "" {
				if r, err := filepath.Rel(commonDir, s.Abs); err == nil && r != "" && r != "." && !strings.HasPrefix(r, "..") {
					rel = filepath.ToSlash(r)
				}
			}
			if rel == s.Base || used[strings.Map(unicode.ToUpper, rel)] {
				vol := filepath.VolumeName(s.Abs)
				trimmed := strings.TrimLeft(strings.TrimPrefix(s.Abs, vol), `\/`)
				if len(vol) == 2 && vol[1] == ':' {
					rel = strings.ToUpper(vol[:1]) + "-drive/" + filepath.ToSlash(trimmed)
				} else if strings.HasPrefix(vol, `\\`) {
					parts := splitNonEmpty(strings.TrimPrefix(vol, `\\`))
					prefix := "share"
					if len(parts) > 0 {
						prefix = strings.Join(parts, "/")
					}
					rel = prefix + "/" + filepath.ToSlash(trimmed)
				} else {
					rel = filepath.ToSlash(trimmed)
				}
			}
		}
		rel = strings.Trim(filepath.ToSlash(rel), "/")
		parts := archivePathParts(rel)
		if len(parts) == 0 {
			return backupSourceRefused("cannot assign an archive entry path for %s", s.Abs)
		}
		for _, part := range parts {
			if cerr := backupzip.CheckName(part); cerr != nil {
				return backupSourceRefused("cannot store %s in a portable zip archive: %v", s.Abs, cerr)
			}
		}
		key := strings.Map(unicode.ToUpper, rel)
		if used[key] {
			return backupSourceRefused("two selected sources map to the same archive entry %q", rel)
		}
		used[key] = true
		s.ArchiveRel = rel
	}
	return nil
}

func resolveArchiveDestination(o *archiveOpts, sources []archiveSourceTarget) (*archiveDestPlan, error) {
	return resolveArchiveDestinationWithDefaults(o, sources, "", "")
}

func resolveArchiveDestinationWithDefaults(o *archiveOpts, sources []archiveSourceTarget, defaultStemOverride, defaultDirOverride string) (*archiveDestPlan, error) {
	defaultStem := "archive"
	defaultDir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if len(sources) == 1 {
		s := sources[0]
		defaultDir = filepath.Dir(s.Abs)
		if s.IsDir {
			defaultStem = backupSourceName(s.Abs, false)
		} else {
			stem := strings.TrimSuffix(s.Base, filepath.Ext(s.Base))
			if stem == "" || backupStemProblem(stem) != "" {
				stem = s.Base
			}
			if backupStemProblem(stem) != "" {
				stem = "archive"
			}
			defaultStem = stem
		}
	} else if len(sources) > 1 {
		parent0 := filepath.Dir(sources[0].Abs)
		sameParent := true
		for _, s := range sources[1:] {
			if !strings.EqualFold(filepath.Dir(s.Abs), parent0) {
				sameParent = false
				break
			}
		}
		if sameParent {
			defaultDir = parent0
		}
	}
	if defaultDirOverride != "" {
		defaultDir = defaultDirOverride
	}
	if defaultStemOverride != "" {
		defaultStem = defaultStemOverride
	}
	if o.stem != "" {
		defaultStem = o.stem
	}
	if why := backupStemProblem(defaultStem); why != "" && o.gen == 0 && o.keepDays == 0 {
		defaultStem = "archive"
	}

	bo := &backupOpts{
		to:          o.to,
		haveTo:      o.haveTo,
		gen:         o.gen,
		keepDays:    o.keepDays,
		keepMonthly: o.keepMonthly,
		stem:        o.stem,
		sec:         o.sec,
		keepZip:     o.keepZip,
	}

	var zipPath string
	var gen *backupGen
	var keep *backupKeep
	if o.gen > 0 {
		g, gerr := backupGenPlan(bo, defaultStem, defaultDir)
		if gerr != nil {
			return nil, gerr
		}
		gen = g
		zipPath = filepath.Join(g.dir, backupGenName(g.stem, g.number, ".zip"))
	} else if o.keepDays > 0 {
		k, kerr := backupKeepPlan(bo, defaultStem, defaultDir)
		if kerr != nil {
			return nil, kerr
		}
		keep = k
		zipPath = k.zipPath
	} else {
		zipName := defaultStem + "-" + time.Now().Format("0601021504") + ".zip"
		zipPath = filepath.Join(defaultDir, zipName)
		if o.haveTo {
			to, aerr := fsx.Abs(o.to)
			if aerr != nil {
				return nil, aerr
			}
			st, serr := os.Stat(to)
			switch {
			case serr == nil && st.IsDir():
				zipPath = filepath.Join(to, zipName)
			case serr == nil:
				return nil, backupDestinationRefused("%s already exists; archive never replaces a file - name a folder or a new file", to)
			case errors.Is(serr, os.ErrNotExist):
				if pst, perr := os.Stat(filepath.Dir(to)); perr != nil || !pst.IsDir() {
					return nil, exitClassf(11, "the folder %s does not exist; to names an existing folder, or a new file inside one", filepath.Dir(to))
				}
				zp, zerr := backupZipPath(to, o.sec)
				if zerr != nil {
					return nil, zerr
				}
				zipPath = zp
			default:
				return nil, serr
			}
		}
	}

	containerPath := strings.TrimSuffix(zipPath, filepath.Ext(zipPath)) + fdsecExtension
	finalPath := zipPath
	if o.sec {
		finalPath = containerPath
	}

	if gen == nil && keep == nil && (!o.sec || o.keepZip) {
		if _, err := os.Lstat(zipPath); err == nil {
			return nil, backupDestinationRefused("%s already exists; archive never replaces a file - name another destination with to", zipPath)
		}
	}
	if gen == nil && keep == nil && o.sec {
		if _, err := os.Lstat(containerPath); err == nil {
			return nil, backupDestinationRefused("%s already exists; archive never replaces a file - name another destination with to", containerPath)
		}
	}

	outDir := filepath.Dir(zipPath)
	for _, s := range sources {
		if s.IsDir {
			if inside, err := fsx.Within(outDir, s.Abs); err != nil {
				return nil, err
			} else if inside {
				return nil, backupDestinationRefused("the archive would be written inside %s, the folder it packs; name a place outside it with to", s.Abs)
			}
		} else {
			if same, err := sameFilePaths(zipPath, s.Abs); err == nil && same {
				return nil, backupDestinationRefused("the archive destination %s is the same file as source %s", zipPath, s.Abs)
			}
			if o.sec {
				if same, err := sameFilePaths(containerPath, s.Abs); err == nil && same {
					return nil, backupDestinationRefused("the archive destination %s is the same file as source %s", containerPath, s.Abs)
				}
			}
		}
	}

	return &archiveDestPlan{
		defaultStem:   defaultStem,
		zipPath:       zipPath,
		containerPath: containerPath,
		finalPath:     finalPath,
		gen:           gen,
		keep:          keep,
	}, nil
}

func walkArchiveSources(sources []archiveSourceTarget, skippedTopLinks []string, o *archiveOpts) (backupzip.Walked, error) {
	var combined backupzip.Walked
	combined.SkippedLinks = append(combined.SkippedLinks, skippedTopLinks...)

	for i := range sources {
		s := &sources[i]
		if guardBudgetStop()() {
			if guardTimeBudgetExpired() && !runStopRequested() {
				return backupzip.Walked{}, guardBudgetErr("stopped while listing archive files; nothing was written")
			}
			return backupzip.Walked{}, backupStopped("nothing was written; the sources are untouched")
		}
		if !s.IsDir {
			fi, err := os.Lstat(s.Abs)
			if err != nil {
				return backupzip.Walked{}, preRunError(fmt.Errorf("the source %s cannot be read: %w", s.Abs, err))
			}
			if o.del || o.wipe {
				f, oerr := os.Open(s.Abs)
				if oerr != nil {
					return backupzip.Walked{}, fmt.Errorf("the source %s cannot be read before archiving: %w", s.Abs, oerr)
				}
				_ = f.Close()
			}
			s.Size = fi.Size()
			s.ModTime = fi.ModTime()
			s.Mode = uint32(fi.Mode().Perm())
			s.FileCount = 1
			s.FileSnap = takeFdsecSnapshot(s.Abs, fi)
			combined.Entries = append(combined.Entries, backupzip.Entry{
				Rel:     s.ArchiveRel,
				Path:    s.Abs,
				Dir:     false,
				Size:    fi.Size(),
				ModTime: fi.ModTime(),
				Attrs:   fsx.AttrsOf(fi),
			})
			combined.Files++
			combined.Bytes += fi.Size()
			continue
		}

		subWalk, err := backupzip.Walk(s.Abs, backupzip.WalkOptions{
			IsLink:    fdsecRefusedReparse,
			SkipLinks: o.skipLinks,
			Stop:      guardBudgetStop(),
			Workers:   workersForPaths(WorkloadMetadataWalk, s.Abs),
		})
		if errors.Is(err, backupzip.ErrStopped) {
			if guardTimeBudgetExpired() && !runStopRequested() {
				return backupzip.Walked{}, guardBudgetErr("stopped while listing archive files; nothing was written")
			}
			return backupzip.Walked{}, backupStopped("nothing was written; the sources are untouched")
		}
		var linkErr *backupzip.LinkError
		if errors.As(err, &linkErr) {
			return backupzip.Walked{}, backupSourceRefused("%v", err)
		}
		var nameErr *backupzip.NameError
		if errors.As(err, &nameErr) {
			return backupzip.Walked{}, backupSourceRefused("%v", err)
		}
		if err != nil {
			return backupzip.Walked{}, err
		}

		s.TreeEntries = subWalk.Entries
		s.SkippedLinks = subWalk.SkippedLinks
		s.FileCount = subWalk.Files
		s.Size = subWalk.Bytes
		s.TreeSnaps = make(map[string]fdsecSourceSnapshot, len(subWalk.Entries))
		for _, e := range subWalk.Entries {
			if e.Dir {
				continue
			}
			efi, serr := os.Lstat(e.Path)
			if serr != nil {
				return backupzip.Walked{}, fmt.Errorf("the source file %s cannot be read: %w", e.Path, serr)
			}
			if o.del || o.wipe {
				f, oerr := os.Open(e.Path)
				if oerr != nil {
					return backupzip.Walked{}, fmt.Errorf("the source file %s cannot be read before archiving: %w", e.Path, oerr)
				}
				_ = f.Close()
			}
			s.TreeSnaps[e.Rel] = takeFdsecSnapshot(e.Path, efi)
		}

		rootInfo, rerr := os.Lstat(s.Abs)
		if rerr != nil {
			return backupzip.Walked{}, preRunError(fmt.Errorf("the source %s cannot be read: %w", s.Abs, rerr))
		}
		if s.ArchiveRel == "" {
			combined.Entries = append(combined.Entries, subWalk.Entries...)
			combined.SkippedLinks = append(combined.SkippedLinks, subWalk.SkippedLinks...)
		} else {
			combined.Entries = append(combined.Entries, backupzip.Entry{
				Rel:     s.ArchiveRel,
				Path:    s.Abs,
				Dir:     true,
				ModTime: s.ModTime,
				Attrs:   fsx.AttrsOf(rootInfo),
			})
			for _, e := range subWalk.Entries {
				e.Rel = s.ArchiveRel + "/" + e.Rel
				combined.Entries = append(combined.Entries, e)
			}
			for _, l := range subWalk.SkippedLinks {
				combined.SkippedLinks = append(combined.SkippedLinks, s.ArchiveRel+"/"+l)
			}
		}
		combined.Files += subWalk.Files
		combined.Bytes += subWalk.Bytes
	}

	if name := archiveEntryClash(combined.Entries); name != "" {
		return backupzip.Walked{}, backupSourceRefused("two selected sources map to the same archive entry %q", name)
	}

	return combined, nil
}

// reproducibleWalk is w as a byte-reproducible zip stores it: entries in the
// ordinal order of their zip names, one time for all, no file attributes. w is
// left as it is, for the sources are compared with it afterwards.
func reproducibleWalk(w backupzip.Walked, mod time.Time) backupzip.Walked {
	entries := append([]backupzip.Entry(nil), w.Entries...)
	for i := range entries {
		entries[i].ModTime = mod
		entries[i].Attrs = 0
	}
	zipName := func(e backupzip.Entry) string {
		if e.Dir {
			return e.Rel + "/"
		}
		return e.Rel
	}
	sort.Slice(entries, func(i, j int) bool { return zipName(entries[i]) < zipName(entries[j]) })
	w.Entries = entries
	return w
}

// archiveEntryClash names the first entry Windows would treat as one with
// another: two of one name, or a name used both as a file and as a folder. The
// walk of a selected folder can meet the path that a same-named file from
// elsewhere was given, and a zip holding both cannot be restored.
func archiveEntryClash(entries []backupzip.Entry) string {
	isDir := make(map[string]bool, len(entries))
	for _, e := range entries {
		key := strings.Map(unicode.ToUpper, e.Rel)
		if dir, seen := isDir[key]; seen && !(dir && e.Dir) {
			return e.Rel
		}
		isDir[key] = e.Dir
	}
	for _, e := range entries {
		key := strings.Map(unicode.ToUpper, e.Rel)
		for i := strings.LastIndexByte(key, '/'); i > 0; i = strings.LastIndexByte(key, '/') {
			key = key[:i]
			if dir, seen := isDir[key]; seen && !dir {
				return e.Rel
			}
		}
	}
	return ""
}

func verifyArchiveSourcesUnchanged(sources []archiveSourceTarget, skipLinks bool) string {
	for _, s := range sources {
		if !s.IsDir {
			if why := s.FileSnap.changedSince(s.Abs); why != "" {
				return fmt.Sprintf("source %s changed (%s)", s.Abs, why)
			}
			continue
		}
		nowWalk, err := backupzip.Walk(s.Abs, backupzip.WalkOptions{
			IsLink:    fdsecRefusedReparse,
			SkipLinks: skipLinks,
			Stop:      guardBudgetStop(),
			Workers:   1,
		})
		if err != nil {
			return fmt.Sprintf("source folder %s could not be walked again (%v)", s.Abs, err)
		}
		if len(nowWalk.Entries) != len(s.TreeEntries) {
			return fmt.Sprintf("source folder %s changed after packing (entry count %d -> %d)", s.Abs, len(s.TreeEntries), len(nowWalk.Entries))
		}
		nowByRel := make(map[string]backupzip.Entry, len(nowWalk.Entries))
		for _, e := range nowWalk.Entries {
			nowByRel[e.Rel] = e
		}
		for _, prev := range s.TreeEntries {
			cur, ok := nowByRel[prev.Rel]
			if !ok || cur.Dir != prev.Dir || cur.Size != prev.Size || !cur.ModTime.Equal(prev.ModTime) {
				return fmt.Sprintf("source folder %s changed at %s after packing", s.Abs, prev.Rel)
			}
			if !prev.Dir {
				snap, hasSnap := s.TreeSnaps[prev.Rel]
				if !hasSnap {
					return fmt.Sprintf("missing pre-pack snapshot for %s", prev.Path)
				}
				if why := snap.changedSince(prev.Path); why != "" {
					return fmt.Sprintf("source file %s changed (%s)", prev.Path, why)
				}
			}
		}
	}
	return ""
}

func checkArchiveWipeHardLinks(sources []archiveSourceTarget) error {
	for _, s := range sources {
		if !s.IsDir {
			refusal, err := wipeLinkRefusal(s.Abs)
			if err != nil {
				return err
			}
			if refusal != nil {
				return &jsonRefusalError{
					code:   12,
					reason: reasonProtectedTarget,
					err:    refusal,
				}
			}
			continue
		}
		for _, e := range s.TreeEntries {
			if e.Dir {
				continue
			}
			refusal, err := wipeLinkRefusal(e.Path)
			if err != nil {
				return err
			}
			if refusal != nil {
				return &jsonRefusalError{
					code:   12,
					reason: reasonProtectedTarget,
					err:    refusal,
				}
			}
		}
	}
	return nil
}

type archiveDeleteResult struct {
	deletedFiles   int64
	freedBytes     int64
	removedSources []string
	remaining      []string
	undoRunID      int64
	undoAvailable  bool
	undoStorage    string
	stopped        bool
	err            error
}

func deleteArchiveSources(o *archiveOpts, sources []archiveSourceTarget, totalFiles, totalBytes int64) archiveDeleteResult {
	res := archiveDeleteResult{
		undoStorage: "none",
	}

	if o.del && !o.permanent {
		res.undoStorage = "recycle-bin"
		j, err := openUndoJournal(undoRunHeader{
			Operation:    "archive-delete",
			Summary:      summarizeTargetList(o.rawSources),
			Undoable:     true,
			Storage:      "recycle-bin",
			PlannedFiles: totalFiles,
			PlannedBytes: totalBytes,
		})
		if err != nil {
			for _, s := range sources {
				res.remaining = append(res.remaining, s.Abs)
			}
			res.err = fmt.Errorf("cannot open undo journal: %w", err)
			return res
		}

		status := "completed"
		deletedItems := 0
		for start := 0; start < len(sources); start += recycleBatchWaveSize {
			if guardBudgetStop()() {
				res.stopped = true
				status = "stopped"
				for k := start; k < len(sources); k++ {
					res.remaining = append(res.remaining, sources[k].Abs)
					runItem("kept", sources[k].Abs, "stopped before removal")
				}
				break
			}
			end := start + recycleBatchWaveSize
			if end > len(sources) {
				end = len(sources)
			}
			wave := sources[start:end]
			intents := make([]undoJournalLine, len(wave))
			paths := make([]string, len(wave))
			for wi, s := range wave {
				opName := undoOpDelete
				if s.IsDir {
					opName = undoOpDeleteDir
				}
				intents[wi] = undoJournalLine{
					Seq:        start + wi + 1,
					Op:         opName,
					Phase:      undoPhaseIntent,
					Src:        s.Abs,
					IsDir:      s.IsDir,
					Size:       s.Size,
					Mtime:      formatUndoTime(s.ModTime),
					Mode:       s.Mode,
					FileCount:  s.FileCount,
					VolumeRoot: s.VolumeRoot,
				}
				paths[wi] = s.Abs
			}
			if werr := j.recordEntries(intents); werr != nil {
				if deletedItems > 0 {
					status = "partial"
				} else {
					status = "failed"
				}
				res.err = werr
				for k := start; k < len(sources); k++ {
					res.remaining = append(res.remaining, sources[k].Abs)
					runItem("kept", sources[k].Abs, werr.Error())
				}
				break
			}

			recs, rerrs := recyclePathsWithLockRetry(nil, paths)
			completions := make([]undoJournalLine, 0, len(wave))
			var firstWaveErr error
			for wi, s := range wave {
				seq := start + wi + 1
				opName := intents[wi].Op
				if rerrs[wi] != nil {
					completions = append(completions, undoJournalLine{Seq: seq, Op: opName, Phase: undoPhaseAborted})
					runItem("failed", s.Abs, rerrs[wi].Error())
					res.remaining = append(res.remaining, s.Abs)
					if firstWaveErr == nil {
						firstWaveErr = rerrs[wi]
					}
					continue
				}
				completions = append(completions, undoJournalLine{
					Seq:         seq,
					Op:          opName,
					Phase:       undoPhaseDone,
					VolumeRoot:  recs[wi].VolumeRoot,
					RecycleInfo: recs[wi].InfoPath,
					RecycleData: recs[wi].DataPath,
				})
				res.deletedFiles += s.FileCount
				res.freedBytes += s.Size
				deletedItems++
				res.removedSources = append(res.removedSources, s.Abs)
				recordReceiptDeleted("deleted", s.Abs, s.Size)
			}
			_ = j.recordEntries(completions)
			if firstWaveErr != nil {
				for k := end; k < len(sources); k++ {
					res.remaining = append(res.remaining, sources[k].Abs)
					runItem("kept", sources[k].Abs, "not removed after earlier deletion error")
				}
				if deletedItems > 0 {
					status = "partial"
				} else {
					status = "failed"
				}
				res.err = firstWaveErr
				break
			}
		}

		_ = j.closeFinish(status, res.deletedFiles, res.freedBytes, res.freedBytes)
		if deletedItems > 0 {
			res.undoRunID = j.runID
			res.undoAvailable = true
			runNumber("runId", j.runID)
			runData("runId", j.runID)
			runUndo(true, "recycle-bin", j.runID)
		}
		return res
	}

	if o.del && o.permanent {
		for idx, s := range sources {
			if guardBudgetStop()() {
				res.stopped = true
				for k := idx; k < len(sources); k++ {
					res.remaining = append(res.remaining, sources[k].Abs)
					runItem("kept", sources[k].Abs, "stopped before removal")
				}
				break
			}
			var rerr error
			if s.IsDir {
				workers := workersForPaths(WorkloadWriteModify, s.Abs)
				rerr = parallelRemoveAll(s.Abs, workers, guardBudgetStop())
			} else {
				rerr = clearReadOnlyAndRemove(s.Abs)
			}
			if rerr != nil {
				runItem("failed", s.Abs, rerr.Error())
				res.remaining = append(res.remaining, s.Abs)
				for k := idx + 1; k < len(sources); k++ {
					res.remaining = append(res.remaining, sources[k].Abs)
					runItem("kept", sources[k].Abs, "not removed after earlier deletion error")
				}
				res.err = rerr
				break
			}
			res.deletedFiles += s.FileCount
			res.freedBytes += s.Size
			res.removedSources = append(res.removedSources, s.Abs)
			recordReceiptDeleted("deleted", s.Abs, s.Size)
		}
		if res.deletedFiles > 0 {
			runUndo(false, "none", 0)
		}
		return res
	}

	// o.wipe: re-verify hard links before overwriting any file.
	if herr := checkArchiveWipeHardLinks(sources); herr != nil {
		for _, s := range sources {
			res.remaining = append(res.remaining, s.Abs)
		}
		res.err = herr
		return res
	}

	for idx, s := range sources {
		if guardBudgetStop()() {
			res.stopped = true
			for k := idx; k < len(sources); k++ {
				res.remaining = append(res.remaining, sources[k].Abs)
				runItem("kept", sources[k].Abs, "stopped before wipe")
			}
			break
		}
		if !s.IsDir {
			if s.Mode&0o200 == 0 {
				_ = os.Chmod(s.Abs, os.FileMode(s.Mode)|0o200)
			}
			preHash := ""
			if isReceiptEnabled() {
				if sum, _, herr := hashFileBufferedSHA256(context.Background(), s.Abs); herr == nil {
					preHash = fmt.Sprintf("%x", sum[:])
				}
			}
			if werr := wipeFileInPlace(s.Abs); werr != nil {
				runItem("failed", s.Abs, werr.Error())
				res.remaining = append(res.remaining, s.Abs)
				for k := idx + 1; k < len(sources); k++ {
					res.remaining = append(res.remaining, sources[k].Abs)
					runItem("kept", sources[k].Abs, "not wiped after earlier wipe error")
				}
				res.err = werr
				break
			}
			res.deletedFiles++
			res.freedBytes += s.Size
			res.removedSources = append(res.removedSources, s.Abs)
			recordReceiptDeletedWithHash("wiped", s.Abs, s.Size, preHash)
			continue
		}

		// Wipe directory entries deepest-first so files are overwritten in place
		// before parent directories are removed.
		entries := append([]backupzip.Entry(nil), s.TreeEntries...)
		sort.Slice(entries, func(i, j int) bool { return entries[i].Rel > entries[j].Rel })
		var dirErr error
		for _, e := range entries {
			if guardBudgetStop()() {
				res.stopped = true
				dirErr = backupStopped("stopped while wiping folder entries")
				break
			}
			if e.Dir {
				if rerr := removeWithLockRetry(nil, e.Path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
					dirErr = rerr
					break
				}
				continue
			}
			if efi, serr := os.Stat(e.Path); serr == nil && efi.Mode().Perm()&0o200 == 0 {
				_ = os.Chmod(e.Path, efi.Mode().Perm()|0o200)
			}
			preHash := ""
			if isReceiptEnabled() {
				if sum, _, herr := hashFileBufferedSHA256(context.Background(), e.Path); herr == nil {
					preHash = fmt.Sprintf("%x", sum[:])
				}
			}
			if werr := wipeFileInPlace(e.Path); werr != nil {
				dirErr = werr
				break
			}
			res.deletedFiles++
			res.freedBytes += e.Size
			recordReceiptDeletedWithHash("wiped", e.Path, e.Size, preHash)
		}
		if dirErr == nil && o.allowSkippedLinksDel {
			for _, relLink := range s.SkippedLinks {
				linkPath := filepath.Join(s.Abs, filepath.FromSlash(relLink))
				if rerr := os.Remove(linkPath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
					dirErr = rerr
					break
				}
			}
		}
		if dirErr == nil {
			if rerr := removeWithLockRetry(nil, s.Abs); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				dirErr = rerr
			}
		}
		if dirErr != nil {
			if !res.stopped {
				runItem("failed", s.Abs, dirErr.Error())
			}
			res.remaining = append(res.remaining, s.Abs)
			for k := idx + 1; k < len(sources); k++ {
				res.remaining = append(res.remaining, sources[k].Abs)
				runItem("kept", sources[k].Abs, "not wiped after earlier wipe error")
			}
			if !res.stopped {
				res.err = dirErr
			}
			break
		}
		res.removedSources = append(res.removedSources, s.Abs)
	}
	if res.deletedFiles > 0 {
		runUndo(false, "none", 0)
	}
	return res
}

func runArchive(o *archiveOpts, hl *HistoryLogger) error {
	var steps []archiveStepStatus
	addStep := func(name, status string, start time.Time, msg string) {
		ms := time.Since(start).Milliseconds()
		if ms < 0 {
			ms = 0
		}
		steps = append(steps, archiveStepStatus{
			Step:      name,
			Status:    status,
			ElapsedMs: ms,
			Message:   msg,
		})
	}

	runStep("preflight", "Checking archive sources and destination")
	tPre := time.Now()
	sources, skippedTopLinks, err := expandArchiveSources(o)
	if err != nil {
		addStep("preflight", "failed", tPre, err.Error())
		runSetData(map[string]interface{}{"steps": steps, "verified": false})
		return err
	}
	if err := assignArchiveRelPaths(sources); err != nil {
		addStep("preflight", "failed", tPre, err.Error())
		runSetData(map[string]interface{}{"steps": steps, "verified": false})
		return err
	}
	dest, err := resolveArchiveDestination(o, sources)
	if err != nil {
		addStep("preflight", "failed", tPre, err.Error())
		runSetData(map[string]interface{}{"steps": steps, "verified": false})
		return err
	}
	addStep("preflight", "done", tPre, fmt.Sprintf("%d source(s) resolved", len(sources)))

	runStep("walk", "Listing the files the archive carries")
	tWalk := time.Now()
	w, err := walkArchiveSources(sources, skippedTopLinks, o)
	if err != nil {
		st := "failed"
		if errors.Is(err, errRunStopped) {
			st = "stopped"
		}
		addStep("walk", st, tWalk, err.Error())
		runSetData(map[string]interface{}{"steps": steps, "verified": false})
		return err
	}
	for _, l := range w.SkippedLinks {
		fmt.Printf("Skipped link (skip-links; what it points to is not in the archive): %s\n", l)
		EmitFindingEvent("info", "Link skipped; what it points to is not in the archive: "+l, map[string]interface{}{"skippedLink": l})
	}
	if n := len(w.SkippedLinks); n > 0 {
		fmt.Printf("%d link(s) left out: this archive does not include link targets.\n", n)
	}
	if (o.del || o.wipe) && len(w.SkippedLinks) > 0 && !o.allowSkippedLinksDel {
		runNumber("skippedLinks", len(w.SkippedLinks))
		refErr := &jsonRefusalError{
			code:        10,
			reason:      reasonSkippedLinks,
			allowOption: "--allow-skipped-links-delete",
			err:         fmt.Errorf("refusing source deletion because %d symlink(s)/junction(s) were skipped; archive without del/wipe or pass --allow-skipped-links-delete", len(w.SkippedLinks)),
		}
		addStep("walk", "refused", tWalk, refErr.Error())
		runSetData(map[string]interface{}{
			"steps":        steps,
			"verified":     false,
			"skippedLinks": len(w.SkippedLinks),
		})
		return refErr
	}
	if gerr := refuseGuardrailPreflight("archive", w.Files, w.Bytes, activeGuardrails()); gerr != nil {
		addStep("walk", "refused", tWalk, gerr.Error())
		runSetData(map[string]interface{}{"steps": steps, "verified": false})
		return gerr
	}
	addStep("walk", "done", tWalk, fmt.Sprintf("%d file(s), %s", w.Files, formatBytes(uint64(w.Bytes))))

	return runArchivePrepared(o, hl, sources, dest, w, steps)
}

func runArchivePrepared(o *archiveOpts, hl *HistoryLogger, sources []archiveSourceTarget, dest *archiveDestPlan, w backupzip.Walked, steps []archiveStepStatus) error {
	addStep := func(name, status string, start time.Time, msg string) {
		ms := time.Since(start).Milliseconds()
		if ms < 0 {
			ms = 0
		}
		steps = append(steps, archiveStepStatus{
			Step:      name,
			Status:    status,
			ElapsedMs: ms,
			Message:   msg,
		})
	}
	var err error
	verifyNeeded := o.verify || o.del || o.wipe || isVerifiedMode() || dest.gen != nil || dest.keep != nil
	deleteMode := archiveDeleteModeString(o)

	if o.del && !o.permanent {
		byVol := make(map[string]int64)
		for _, s := range sources {
			byVol[s.VolumeRoot] += s.Size
		}
		ok, reason, perr := checkRecyclePreflight(byVol)
		if perr != nil {
			return perr
		}
		if !ok && !isDryRun() {
			return undoPreflightRefusal(reason, "pass --permanent to archive and delete sources permanently without undo")
		}
	}
	if o.wipe {
		if herr := checkArchiveWipeHardLinks(sources); herr != nil {
			return herr
		}
	}

	level, saving := o.level, 0.0
	if isDryRun() {
		if level < 0 {
			level = 0
		}
		projected := w.Bytes + int64(len(w.Entries))*256 + 4096
		need := projected
		if o.sec {
			need = 2*projected + 64<<10
		}
		if free, ferr := fdsecFreeSpaceFor(filepath.Dir(dest.zipPath)); ferr == nil && free < need {
			return exitClassf(13, "%s has %s free and this archive needs about %s; free some space or name another destination with to", filepath.Dir(dest.zipPath), formatBytes(uint64(free)), formatBytes(uint64(need)))
		}
		undoFeasible := false
		undoStorage := "none"
		if o.del && !o.permanent {
			undoFeasible = true
			undoStorage = "recycle-bin"
		}
		var plannedFree int64
		if o.del || o.wipe {
			plannedFree = w.Bytes
		}
		runNumber("plannedFiles", w.Files)
		runNumber("plannedBytes", w.Bytes)
		runNumber("plannedTransferBytes", projected)
		runNumber("plannedFreeBytes", plannedFree)
		runNumber("skippedLinks", len(w.SkippedLinks))
		runNumber("archivedFiles", int64(0))
		runNumber("deletedFiles", int64(0))
		runNumber("freedBytes", int64(0))
		runSetData(map[string]interface{}{
			"dryRun":               true,
			"archivePath":          dest.finalPath,
			"sealed":               o.sec,
			"keepZip":              o.keepZip,
			"verifyRequired":       verifyNeeded,
			"deleteMode":           deleteMode,
			"level":                level,
			"undoFeasible":         undoFeasible,
			"undoStorage":          undoStorage,
			"requiresConfirmation": (o.del || o.wipe) && !o.yes,
			"steps":                steps,
		})
		fmt.Printf("Dry run (archive): would pack %s file(s) (%s) -> %s (delete=%s); nothing written.\n",
			formatCount(w.Files), formatBytes(uint64(w.Bytes)), dest.finalPath, deleteMode)
		return nil
	}

	autoYes := o.yes || os.Getenv("FILEDO_AUTO_CONFIRM") == "1"
	if o.del {
		summary := fmt.Sprintf("Archive and delete: %d source(s), %s file(s) (%s) -> %s",
			len(sources), formatCount(w.Files), formatBytes(uint64(w.Bytes)), dest.finalPath)
		if o.permanent {
			summary += " -> PERMANENT DELETE after verification (cannot be undone)"
		} else {
			summary += " -> Windows Recycle Bin after verification (undoable)"
		}
		if err := confirmUndoableOp("archiving and deleting sources", summary, o.yes); err != nil {
			return err
		}
	} else if o.wipe {
		fmt.Printf("\nArchive and WIPE will pack, verify, and then overwrite and remove %d source(s) (%s file(s), %s) -> %s\n",
			len(sources), formatCount(w.Files), formatBytes(uint64(w.Bytes)), dest.finalPath)
		fmt.Printf("There is no Recycle Bin copy once wiped.\n")
		fmt.Printf("Honest caveat: on SSDs, copy-on-write and journaled volumes, overwrite-in-place\nlowers the odds of recovery but does not guarantee erasure.\n")
		if !autoYes {
			if jsonOutputMode {
				return refuseInteractivePrompt("archiving and wiping sources requires confirmation", "--yes")
			}
			if !term.IsTerminal(int(os.Stdin.Fd())) {
				return confirmDeclinedError("wiping sources requires confirmation; pass --yes to proceed without a prompt")
			}
			fmt.Printf("Type WIPE to continue: ")
			line, rerr := readConsoleLine()
			if rerr != nil || strings.TrimSpace(line) != "WIPE" {
				return confirmDeclinedError("archive wipe cancelled by user; nothing was written or wiped")
			}
		}
	}

	var cred fdsec.Credential
	if o.sec {
		cred, err = resolveCredential(o.cred, true, "Password (no echo; empty = obfuscation only, no secrecy): ")
		if err != nil {
			return err
		}
		if len(cred) == 0 {
			fmt.Println("Note: the password is EMPTY - the sealed archive is obfuscation only, with no secrecy: anyone can open it.")
		}
	}

	// The probe works against a deadline, so its choice may differ between runs.
	if level < 0 && o.mtime != nil {
		level = 6
	}
	if level < 0 {
		runStep("probe", "Choosing the zip density")
		tProbe := time.Now()
		p, perr := backupzip.Probe(w, nil, guardBudgetStop())
		if errors.Is(perr, backupzip.ErrStopped) {
			if guardTimeBudgetExpired() && !runStopRequested() {
				addStep("probe", "stopped", tProbe, "time budget expired")
				return guardBudgetErr("stopped while probing density; nothing was written")
			}
			addStep("probe", "stopped", tProbe, "stopped by caller")
			return backupStopped("nothing was written; the sources are untouched")
		}
		if perr != nil {
			addStep("probe", "failed", tProbe, perr.Error())
			return perr
		}
		level, saving = p.Level, p.ChosenSaving()
		runNumber("probeSeconds", p.Seconds)
		addStep("probe", "done", tProbe, fmt.Sprintf("level %d", level))
	}
	if saving < 0 || level == 0 {
		saving = 0
	}

	projected := int64(float64(w.Bytes)*(1-saving/100)) + int64(len(w.Entries))*256 + 4096
	need := projected
	if o.sec {
		need = 2*projected + 64<<10
	}
	if free, ferr := fdsecFreeSpaceFor(filepath.Dir(dest.zipPath)); ferr == nil && free < need {
		return exitClassf(13, "%s has %s free and this archive needs about %s; free some space or name another destination with to", filepath.Dir(dest.zipPath), formatBytes(uint64(free)), formatBytes(uint64(need)))
	}

	if dest.gen != nil || dest.keep != nil {
		partials := []string{fsx.PartialName(dest.zipPath)}
		if o.sec {
			partials = append(partials, fsx.PartialName(dest.containerPath))
		}
		for _, p := range partials {
			if cerr := backupGenClearPartial(p); cerr != nil {
				return cerr
			}
		}
		if o.sec {
			removeFdsecPartials(fsx.PartialName(dest.containerPath))
		}
	}

	runStep("pack", "Packing the zip")
	tPack := time.Now()
	tracker := NewProgressTracker(w.Files, w.Bytes)
	packOpts := backupzip.PackOptions{
		Level:       level,
		Name:        dest.defaultStem,
		Stop:        guardBudgetStop(),
		Keep:        o.sec || verifyNeeded,
		Workers:     workersForPaths(WorkloadBackupCPU, filepath.Dir(dest.zipPath)),
		ReadWorkers: workersForPaths(WorkloadCPURead, sources[0].Abs),
		BufferSize:  scaledBufferSize(1<<20, 4<<20, 64<<10),
		RegisterCleanup: func(cleanup func()) func() {
			return globalInterruptHandler.AddCleanup(func() {
				if globalInterruptHandler.IsForceExit() {
					cleanup()
				}
			})
		},
		Progress: func(files, bytes int64) {
			tracker.Update(files, bytes)
			tracker.PrintProgress("pack")
		},
	}
	if isTurboMode() {
		packOpts.MaxParallelFileSize = 64 << 20
		packOpts.MaxInFlightBytes = 512 << 20
	} else if isBackgroundMode() {
		packOpts.Workers = 1
		packOpts.ReadWorkers = 1
	}
	var zipHash producedHash
	if isVerifiedMode() {
		packOpts.OnFlushed = func(partialPath string, sum [sha256.Size]byte, size int64) error {
			if err := verifyWrittenFile(context.Background(), partialPath, sum, size); err != nil {
				return err
			}
			zipHash = producedHash{sum: sum, size: size, ok: true}
			return nil
		}
	}
	packWalk := w
	if o.mtime != nil {
		packWalk = reproducibleWalk(w, *o.mtime)
		// The parallel writer lays an entry out differently from the streaming one.
		packOpts.Workers = 1
	}

	res, err := backupzip.Pack(dest.zipPath, packWalk, packOpts)
	if err != nil {
		if errors.Is(err, backupzip.ErrStopped) {
			addStep("pack", "stopped", tPack, err.Error())
			runNumber("archivedFiles", int64(0))
			runNumber("deletedFiles", int64(0))
			runNumber("keptFiles", w.Files)
			runSetData(map[string]interface{}{
				"verified":      false,
				"deleteMode":    deleteMode,
				"archivedFiles": int64(0),
				"deletedFiles":  int64(0),
				"keptFiles":     w.Files,
				"steps":         steps,
			})
			if guardTimeBudgetExpired() && !runStopRequested() {
				return guardBudgetErr(fmt.Sprintf("packed %d of %d file(s); partial archive discarded", res.Files, w.Files))
			}
			return backupStopped("nothing was written; the sources are untouched")
		}
		addStep("pack", "failed", tPack, err.Error())
		runNumber("archivedFiles", int64(0))
		runNumber("deletedFiles", int64(0))
		runNumber("keptFiles", w.Files)
		runSetData(map[string]interface{}{
			"verified":      false,
			"deleteMode":    deleteMode,
			"archivedFiles": int64(0),
			"deletedFiles":  int64(0),
			"keptFiles":     w.Files,
			"steps":         steps,
		})
		return err
	}
	fmt.Println()
	addStep("pack", "done", tPack, fmt.Sprintf("%d file(s) packed", res.Files))

	partialPath := res.Path
	partialUnregister := func() {}
	if packOpts.Keep {
		partialUnregister = globalInterruptHandler.AddCleanup(func() {
			if globalInterruptHandler.IsForceExit() {
				os.Remove(partialPath)
			}
		})
		defer partialUnregister()
	}

	verified := false
	if verifyNeeded {
		runStep("verify", "Verifying archive integrity before committing")
		tVerify := time.Now()
		if archiveBeforeVerify != nil {
			archiveBeforeVerify(partialPath)
		}
		vTracker := NewProgressTracker(res.Files, res.Bytes)
		vres, verr := backupzip.VerifyArchive(partialPath, backupzip.VerifyArchiveOptions{
			Stop:    guardBudgetStop(),
			Workers: workersForPaths(WorkloadBackupCPU, partialPath),
			Progress: func(files, bytes int64) {
				vTracker.Update(files, bytes)
				vTracker.PrintProgress("verify")
			},
		})
		if verr == nil && (vres.Files != res.Files || vres.Bytes != res.Bytes) {
			verr = fmt.Errorf("%w: archive holds %d file(s) and %d bytes, expected %d file(s) and %d bytes",
				backupzip.ErrVerify, vres.Files, vres.Bytes, res.Files, res.Bytes)
		}
		if verr != nil {
			fmt.Println()
			partialUnregister()
			_ = os.Remove(partialPath)
			st := "failed"
			if errors.Is(verr, backupzip.ErrStopped) {
				st = "stopped"
			}
			addStep("verify", st, tVerify, verr.Error())
			runNumber("archivedFiles", int64(0))
			runNumber("deletedFiles", int64(0))
			runNumber("keptFiles", w.Files)
			runSetData(map[string]interface{}{
				"verified":      false,
				"deleteMode":    deleteMode,
				"archivedFiles": int64(0),
				"deletedFiles":  int64(0),
				"keptFiles":     w.Files,
				"steps":         steps,
			})
			switch {
			case errors.Is(verr, backupzip.ErrStopped):
				if guardTimeBudgetExpired() && !runStopRequested() {
					return guardBudgetErr("stopped during archive verification; partial archive discarded and sources untouched")
				}
				return backupStopped("verification stopped; partial archive discarded and sources untouched")
			case errors.Is(verr, backupzip.ErrVerify), errors.Is(verr, backupzip.ErrChecksum), errors.Is(verr, backupzip.ErrHostileEntry):
				return defectf("archive verification failed (%v); partial archive discarded and sources untouched", verr)
			default:
				return backupVerifyReadError(partialPath, verr)
			}
		}
		fmt.Println()
		verified = true
		addStep("verify", "done", tVerify, fmt.Sprintf("%d file(s) verified", vres.Files))
	}

	var archiveBytes int64 = res.Size
	var keptZipPath string
	var retireErr error
	var genRetired bool
	var keepRetired, keepKept, keepMonthlyKept int
	var sealHash producedHash

	if o.sec {
		runStep("seal", "Sealing the verified zip into a .fd-sec container")
		tSeal := time.Now()
		zfi, zerr := os.Stat(partialPath)
		if zerr != nil {
			partialUnregister()
			_ = os.Remove(partialPath)
			addStep("seal", "failed", tSeal, zerr.Error())
			return zerr
		}
		meta := fdsecMetadataFromStat(zfi)
		meta.Name = filepath.Base(dest.zipPath)
		sealPath := dest.containerPath
		if dest.gen != nil || dest.keep != nil {
			sealPath = fsx.PartialName(dest.containerPath)
		}
		sealUnregister := globalInterruptHandler.AddCleanup(func() {
			if globalInterruptHandler.IsForceExit() {
				removeFdsecPartials(sealPath)
				if dest.gen != nil || dest.keep != nil {
					_ = os.Remove(sealPath)
				}
				_ = os.Remove(partialPath)
			}
		})
		defer sealUnregister()

		removeOldFdsecPartials(sealPath)
		rbOpt := fdsecReadBackVerifyOpt()
		if isVerifiedMode() {
			rbOpt = fdsec.WithReadBackVerify(func(tmpPath string, sum [sha256.Size]byte, size int64) error {
				if err := verifyWrittenFile(context.Background(), tmpPath, sum, size); err != nil {
					return err
				}
				sealHash = producedHash{sum: sum, size: size, ok: true}
				return nil
			})
		}
		info, serr := fdsec.PackFile(sealPath, partialPath, meta, cred, fdsec.Params{}, newFdsecTracker("seal", zfi.Size()), fdsecStreamStop(), rbOpt)
		if fdsecStopped(serr) {
			partialUnregister()
			sealUnregister()
			_ = os.Remove(partialPath)
			addStep("seal", "stopped", tSeal, serr.Error())
			return backupStopped(fdsecEndProgress() + "no container was written; sources are untouched")
		}
		if serr != nil {
			partialUnregister()
			sealUnregister()
			_ = os.Remove(partialPath)
			addStep("seal", "failed", tSeal, serr.Error())
			return serr
		}
		if o.keepZip {
			partialUnregister()
			if kerr := renameNoReplaceWithLockRetry(nil, partialPath, dest.zipPath); kerr != nil {
				_ = os.Remove(partialPath)
				addStep("seal", "failed", tSeal, kerr.Error())
				return fmt.Errorf("the sealed archive was written to %s, but the requested zip could not be kept: %w", dest.containerPath, kerr)
			}
			keptZipPath = dest.zipPath
		} else {
			partialUnregister()
			_ = os.Remove(partialPath)
		}

		if dest.gen != nil {
			var cerr error
			genRetired, cerr = backupGenCommit(sealPath, dest.gen, sealUnregister)
			if cerr != nil {
				addStep("seal", "failed", tSeal, cerr.Error())
				return cerr
			}
			backupGenReport(dest.gen, genRetired)
		} else if dest.keep != nil {
			if cerr := backupKeepCommit(sealPath, dest.keep, sealUnregister); cerr != nil {
				addStep("seal", "failed", tSeal, cerr.Error())
				return cerr
			}
			dest.finalPath, dest.containerPath = dest.keep.finalPath, dest.keep.finalPath
			keepRetired, keepKept, keepMonthlyKept, retireErr = backupKeepRetire(dest.keep)
		} else {
			sealUnregister()
		}
		verified = true
		archiveBytes = info.TotalLen
		addStep("seal", "done", tSeal, fmt.Sprintf("sealed container %s", formatBytes(uint64(info.TotalLen))))
	} else {
		if dest.gen != nil {
			var cerr error
			genRetired, cerr = backupGenCommit(partialPath, dest.gen, partialUnregister)
			if cerr != nil {
				return cerr
			}
			backupGenReport(dest.gen, genRetired)
		} else if dest.keep != nil {
			if cerr := backupKeepCommit(partialPath, dest.keep, partialUnregister); cerr != nil {
				return cerr
			}
			dest.finalPath, dest.zipPath = dest.keep.finalPath, dest.keep.zipPath
			keepRetired, keepKept, keepMonthlyKept, retireErr = backupKeepRetire(dest.keep)
		} else if packOpts.Keep {
			if guardBudgetStop()() {
				partialUnregister()
				_ = os.Remove(partialPath)
				if guardTimeBudgetExpired() && !runStopRequested() {
					return guardBudgetErr("stopped before committing verified archive; partial archive discarded and sources untouched")
				}
				return backupStopped("stopped before committing archive; sources are untouched")
			}
			partialUnregister()
			if rerr := renameNoReplaceWithLockRetry(nil, partialPath, dest.zipPath); rerr != nil {
				_ = os.Remove(partialPath)
				return rerr
			}
		}
		if st, serr := os.Stat(dest.finalPath); serr == nil {
			archiveBytes = st.Size()
		}
	}

	// Publish committed archive metadata immediately so even a subsequent
	// source-deletion refusal or mid-delete failure reports the verified archive.
	runNumber("files", res.Files)
	runNumber("bytes", res.Bytes)
	runNumber("archivedFiles", res.Files)
	runNumber("archivedBytes", res.Bytes)
	runNumber("archiveBytes", archiveBytes)
	runNumber("level", level)
	runArtifact("archive", dest.finalPath)
	if o.hash || isVerifiedMode() {
		chosen := zipHash
		if o.sec {
			chosen = sealHash
		}
		if herr := recordProducedArchiveHash(dest.finalPath, chosen, o.sec && o.keepZip); herr != nil {
			return herr
		}
	}
	recordReceiptFileFromDisk("archived", summarizeTargetList(o.rawSources), dest.finalPath, verified)
	hl.SetResult("archive", dest.finalPath)
	if keptZipPath != "" {
		runArtifact("zip", keptZipPath)
		recordReceiptFileFromDisk("archived", summarizeTargetList(o.rawSources), keptZipPath, true)
		hl.SetResult("zip", keptZipPath)
	}
	if o.sec {
		secrecy := "encrypted"
		if len(cred) == 0 {
			secrecy = "obfuscation only - NO SECRECY (empty password)"
		}
		hl.SetResult("secrecy", secrecy)
	}

	journalChainArchive(o, sources, dest.finalPath, keptZipPath)

	var delRes archiveDeleteResult
	if o.del || o.wipe {
		runStep("delete", "Verifying sources stayed unchanged and removing them")
		tDel := time.Now()
		if guardBudgetStop()() {
			for _, s := range sources {
				delRes.remaining = append(delRes.remaining, s.Abs)
			}
			delRes.stopped = true
			addStep("delete", "stopped", tDel, "stopped before source deletion; verified archive preserved")
			runNumber("deletedFiles", int64(0))
			runNumber("freedBytes", int64(0))
			runNumber("keptFiles", res.Files)
			runSetData(map[string]interface{}{
				"archivePath":        dest.finalPath,
				"sealed":             o.sec,
				"verified":           verified,
				"deleteMode":         deleteMode,
				"archivedFiles":      res.Files,
				"archivedBytes":      res.Bytes,
				"archiveBytes":       archiveBytes,
				"deletedFiles":       int64(0),
				"freedBytes":         int64(0),
				"keptFiles":          res.Files,
				"remainingSources":   delRes.remaining,
				"artifactsRemaining": true,
				"steps":              steps,
			})
			if guardTimeBudgetExpired() && !runStopRequested() {
				return guardBudgetErr(fmt.Sprintf("verified archive kept at %s, stopped before source deletion", dest.finalPath))
			}
			return backupStopped(fmt.Sprintf("verified archive kept at %s; sources were not deleted", dest.finalPath))
		}

		if archiveBeforeDelete != nil {
			archiveBeforeDelete(sources)
		}
		if dirtyWhy := verifyArchiveSourcesUnchanged(sources, o.skipLinks); dirtyWhy != "" {
			for _, s := range sources {
				delRes.remaining = append(delRes.remaining, s.Abs)
				runItem("kept", s.Abs, dirtyWhy)
			}
			addStep("delete", "refused", tDel, dirtyWhy)
			runNumber("deletedFiles", int64(0))
			runNumber("freedBytes", int64(0))
			runNumber("keptFiles", res.Files)
			runSetData(map[string]interface{}{
				"archivePath":        dest.finalPath,
				"sealed":             o.sec,
				"verified":           verified,
				"deleteMode":         deleteMode,
				"archivedFiles":      res.Files,
				"archivedBytes":      res.Bytes,
				"archiveBytes":       archiveBytes,
				"deletedFiles":       int64(0),
				"freedBytes":         int64(0),
				"keptFiles":          res.Files,
				"remainingSources":   delRes.remaining,
				"artifactsRemaining": true,
				"steps":              steps,
			})
			return &jsonRefusalError{
				code:   2,
				reason: reasonSourceChanged,
				err:    fmt.Errorf("verified archive kept at %s, but source deletion was refused because %s", dest.finalPath, dirtyWhy),
			}
		}

		delRes = deleteArchiveSources(o, sources, res.Files, res.Bytes)
		delStatus := "done"
		delMsg := fmt.Sprintf("%d file(s) removed", delRes.deletedFiles)
		if delRes.stopped {
			delStatus = "stopped"
			delMsg = "stopped during source deletion"
		} else if delRes.err != nil {
			if delRes.deletedFiles > 0 {
				delStatus = "partial"
			} else {
				delStatus = "failed"
			}
			delMsg = delRes.err.Error()
		}
		addStep("delete", delStatus, tDel, delMsg)
	}

	keptFiles := res.Files - delRes.deletedFiles
	if keptFiles < 0 {
		keptFiles = 0
	}
	runNumber("deletedFiles", delRes.deletedFiles)
	runNumber("freedBytes", delRes.freedBytes)
	runNumber("keptFiles", keptFiles)

	data := map[string]interface{}{
		"archivePath":   dest.finalPath,
		"sealed":        o.sec,
		"verified":      verified,
		"deleteMode":    deleteMode,
		"archivedFiles": res.Files,
		"archivedBytes": res.Bytes,
		"archiveBytes":  archiveBytes,
		"deletedFiles":  delRes.deletedFiles,
		"freedBytes":    delRes.freedBytes,
		"keptFiles":     keptFiles,
		"steps":         steps,
	}
	if keptZipPath != "" {
		data["keptZipPath"] = keptZipPath
	}
	if !o.sec {
		data["format"] = "zip"
	}
	if o.del || o.wipe {
		data["undoable"] = delRes.undoAvailable
		data["storage"] = delRes.undoStorage
		data["artifactsRemaining"] = len(delRes.remaining) > 0
		if len(delRes.removedSources) > 0 {
			data["removedSources"] = delRes.removedSources
		}
		if len(delRes.remaining) > 0 {
			data["remainingSources"] = delRes.remaining
		}
	}
	runSetData(data)

	extra := ""
	if dest.gen != nil {
		extra = ", " + backupGenNote(dest.gen, genRetired)
	} else if dest.keep != nil {
		extra = ", " + backupKeepNote(dest.keep, keepRetired, keepKept, keepMonthlyKept)
	} else if !o.sec {
		extra = zipFormatNote(dest.finalPath)
	}
	switch {
	case o.del && !o.permanent && delRes.undoRunID > 0:
		fmt.Printf("OK -> %s (%s files, %s -> %s%s; verified=%v; recycled %s file(s), %s, undo run %d)\n",
			dest.finalPath, formatCount(res.Files), formatBytes(uint64(res.Bytes)), formatBytes(uint64(archiveBytes)),
			extra, verified, formatCount(delRes.deletedFiles), formatBytes(uint64(delRes.freedBytes)), delRes.undoRunID)
	case o.del || o.wipe:
		fmt.Printf("OK -> %s (%s files, %s -> %s%s; verified=%v; %s removed %s file(s), %s)\n",
			dest.finalPath, formatCount(res.Files), formatBytes(uint64(res.Bytes)), formatBytes(uint64(archiveBytes)),
			extra, verified, deleteMode, formatCount(delRes.deletedFiles), formatBytes(uint64(delRes.freedBytes)))
	default:
		fmt.Printf("OK -> %s (level %d, %s files, %s -> %s%s; verified=%v)\n",
			dest.finalPath, level, formatCount(res.Files), formatBytes(uint64(res.Bytes)), formatBytes(uint64(archiveBytes)),
			extra, verified)
	}

	if delRes.stopped {
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr(fmt.Sprintf("verified archive kept at %s; removed %d of %d source file(s)", dest.finalPath, delRes.deletedFiles, res.Files))
		}
		return backupStopped(fmt.Sprintf("verified archive kept at %s; removed %d of %d source file(s)", dest.finalPath, delRes.deletedFiles, res.Files))
	}
	if delRes.err != nil {
		return delRes.err
	}
	return retireErr
}
