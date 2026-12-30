package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/term"

	"filedo/backupset"
	"filedo/backupzip"
	"filedo/callstat"
	"filedo/fdsec"
	"filedo/fsx"
)

// The backup pair (SP-0198):
//
//	filedo backup <folder|drive|\\server\share\folder> [to <dir-or-file>] [level <0-9>]
//	             [gen <1-999> [stem <name>] | keep-days <1-999> [keep-monthly] [stem <name>]]
//	             [sec] [keep-zip] [root] [--include-root] [skip-links] [p:<pw>|pf:<file>|pe:<VAR>|k:<keyfile>] [y]
//	             [--exclude-dir <name>].. [--exclude-file <glob>]..
//	filedo restore <archive.zip|archive.fd-sec> [to <dir>] [suffix] [del]
//	              [p:<pw>|pf:<file>|pe:<VAR>|k:<keyfile>] [y]
//
// backup makes a restorable copy, not a backup product: no schedule, no
// catalogue, each copy whole (spec 3.2). The result is a plain zip that opens
// in any zip tool, or - with sec - that zip sealed into one .fd-sec. gen keeps a
// bounded numbered set instead of a stamped file (backup_generation.go, SP-0208);
// keep-days and keep-monthly prune dated files older than N days while keeping
// the earliest file of each calendar month forever (backup_retention.go, SP-0230).
// Both verbs speak the supervisor vocabulary of CLI-EVENT-STREAM rule 11; a
// container that does not open ends with its own class, 3, 4 or 6, which rule 11
// does not use (FDSEC-BEHAVIOUR 1.9 section 21 item 4).

// backupOptionWords are the words the two verbs take as options. The redactor
// reads the same table, so a word kept in history is one the parser knows.
var backupOptionWords = map[string]bool{
	"sec": true, "keep-zip": true, "keep-monthly": true, "root": true, "--include-root": true, "skip-links": true,
	"suffix": true, "del": true, "delete": true, "into-existing": true, "--into-existing": true,
	"y": true, "-y": true, "--yes": true, "-yes": true, "--force": true, "force": true,
	"--permanent": true, "--no-undo": true,
	"--hash": true, "-hash": true,
	// Read by the history logger, not by the verb (NewHistoryLogger).
	"nohist": true, "no_history": true,
}

// backupOpts is the parsed command line of either verb.
type backupOpts struct {
	src          string
	to           string
	haveTo       bool
	level        int    // -1: the probe chooses
	gen          int    // the keep-count of a numbered set, 1..999; 0: no set (SP-0208)
	keepDays     int    // dated retention window in days, 1..999; 0: no dated retention (SP-0230)
	keepMonthly  bool   // keep earliest backup of each calendar month forever (SP-0230)
	stem         string // the set's stem, "" for the source folder's name
	sec          bool
	keepZip      bool
	root         bool
	includeRoot  bool
	skipLinks    bool
	suffix       bool
	intoExisting bool // restore straight into the existing `to` folder (FILEDO-0349)
	conflict     ConflictPolicy
	haveConflict bool
	del          bool
	yes          bool
	permanent    bool
	hash         bool
	cred         credArg
	// excludes are the --exclude-dir and --exclude-file rules, matched as
	// copy matches them (CLI-EVENT-STREAM 0.21 item O); nil: none.
	excludes *copyExcludeFilter
}

// backupExcludeFlag reads an exclusion option, `--exclude-dir build` or
// `--exclude-file=*.tmp`: the canonical flag, its inline value and whether it
// had one; "" when t is not an exclusion option.
func backupExcludeFlag(t string) (flag, inline string, hasEq bool) {
	key, val, eq := strings.Cut(t, "=")
	switch strings.ToLower(key) {
	case copyExcludeDirFlag, "-exclude-dir":
		return copyExcludeDirFlag, val, eq
	case copyExcludeFileFlag, "-exclude-file":
		return copyExcludeFileFlag, val, eq
	}
	return "", "", false
}

// parseBackupArgs reads the words after the verb. The first word that is not
// an option is the source; any other word is refused without being quoted,
// because it may be a password typed without its p: (CLI-EVENT-STREAM rule 13).
func parseBackupArgs(verb string, args []string) (*backupOpts, error) {
	o := &backupOpts{level: -1}
	for i := 0; i < len(args); i++ {
		t := args[i]
		lt := strings.ToLower(t)
		if flag, inline, hasEq := backupExcludeFlag(t); flag != "" {
			if verb != "backup" {
				return nil, exitClassf(10, "%s is a backup option; restore unpacks the whole archive", flag)
			}
			v, verr := consumeFlagValue(args, &i, flag, inline, hasEq)
			if verr != nil {
				return nil, verr
			}
			if o.excludes == nil {
				o.excludes = newCopyExcludeFilter()
			}
			add := o.excludes.addDir
			if flag == copyExcludeFileFlag {
				add = o.excludes.addFile
			}
			if aerr := add(flag, v); aerr != nil {
				return nil, aerr
			}
			continue
		}
		if isFlag, _, _ := isConflictFlagToken(t); isFlag {
			if verb == "backup" {
				return nil, exitClassf(10, "--on-conflict is a restore option; backup never replaces an existing archive")
			}
			p, perr := consumeConflictFlag(args, &i)
			if perr != nil {
				return nil, perr
			}
			if o.suffix && p != ConflictRename {
				return nil, exitClassf(10, "conflicting conflict options: suffix cannot be combined with --on-conflict %s", string(p))
			}
			merged, merr := mergeConflictPolicy(o.conflict, p, t)
			if merr != nil {
				return nil, merr
			}
			o.conflict = merged
			o.haveConflict = true
			continue
		}
		switch {
		case lt == "to":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "to needs a destination")
			}
			o.to, o.haveTo = args[i+1], true
			i++
		case lt == "level" && verb == "backup":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "level needs a number from 0 (store, no compression) to 9 (densest)")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 0 || n > 9 {
				return nil, exitClassf(10, "level takes a number from 0 (store, no compression) to 9 (densest)")
			}
			o.level = n
			i++
		case lt == "gen" && verb == "backup":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "gen needs the keep-count, a number from 1 to 999: filedo backup <source> gen 7")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 1 || n > backupGenMax {
				return nil, exitClassf(10, "gen takes the keep-count, a number from 1 to 999")
			}
			o.gen = n
			i++
		case lt == "keep-days" && verb == "backup":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "keep-days needs the number of days from 1 to 999: filedo backup <source> keep-days 7")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 1 || n > backupGenMax {
				return nil, exitClassf(10, "keep-days takes a number of days from 1 to 999")
			}
			o.keepDays = n
			i++
		case lt == "stem" && verb == "backup":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "stem needs a name: one file-name part")
			}
			if why := backupStemProblem(args[i+1]); why != "" {
				return nil, exitClassf(10, "the stem is one file-name part, and this one is refused: %s", why)
			}
			o.stem = args[i+1]
			i++
		case backupOptionWords[lt]:
			switch lt {
			case "sec":
				o.sec = true
			case "keep-zip":
				o.keepZip = true
			case "keep-monthly":
				o.keepMonthly = true
			case "root":
				o.root = true
			case "--include-root":
				o.includeRoot = true
			case "skip-links":
				o.skipLinks = true
			case "suffix":
				if o.haveConflict && o.conflict != ConflictRename {
					return nil, exitClassf(10, "conflicting conflict options: suffix cannot be combined with --on-conflict %s", string(o.conflict))
				}
				o.suffix = true
			case "into-existing", "--into-existing":
				if verb == "backup" {
					return nil, exitClassf(10, "into-existing is a restore option")
				}
				o.intoExisting = true
			case "del", "delete":
				o.del = true
			case "--permanent", "--no-undo":
				o.permanent = true
			case "--hash", "-hash":
				o.hash = true
			case "nohist", "no_history":
			default:
				o.yes = true
			}
		case backupCredentialWord(t, o.src == ""):
			if o.cred.given() {
				return nil, exitClassf(10, "one password source only: p:, pf:, pe: or k:")
			}
			a, _ := credentialToken(t)
			o.cred = a
		case o.src == "":
			o.src = t
		default:
			return nil, exitClassf(10, "%s takes one %s and the words listed by filedo -?; a second word that is not an option was given (it is not repeated here, in case it is a password - a password is written p:<password>)", verb, map[string]string{"backup": "source", "restore": "archive"}[verb])
		}
	}
	if o.src == "" {
		if verb == "backup" {
			return nil, exitClassf(10, "backup needs a source: filedo backup <folder|drive|\\\\server\\share\\folder>")
		}
		return nil, exitClassf(10, "restore needs an archive: filedo restore <backup.zip|backup.fd-sec>")
	}
	if verb == "backup" {
		switch {
		case o.suffix || o.del:
			return nil, exitClassf(10, "suffix and del are restore words; backup never changes the source")
		case o.permanent:
			return nil, exitClassf(10, "--permanent and --no-undo are restore options; backup never changes the source")
		case o.keepZip && !o.sec:
			return nil, exitClassf(10, "keep-zip keeps the zip a sealed backup was made from; it needs sec")
		case o.gen > 0 && o.keepDays > 0:
			return nil, exitClassf(10, "gen and keep-days cannot be combined: use either a numbered set (gen) or a dated retention set (keep-days)")
		case o.keepMonthly && o.keepDays == 0:
			return nil, exitClassf(10, "keep-monthly keeps the first backup of each month when keep-days retires older backups; it needs keep-days: filedo backup <source> keep-days 7 keep-monthly")
		case o.stem != "" && o.gen == 0 && o.keepDays == 0:
			return nil, exitClassf(10, "stem names the set of a numbered or dated-retention backup; it needs gen or keep-days: filedo backup <source> gen 7 stem <name>")
		case (o.gen > 0 || o.keepDays > 0) && o.keepZip:
			return nil, exitClassf(10, "keep-zip is not combined with gen or keep-days: a kept zip would stand outside the set and never be retired")
		case o.includeRoot && o.root:
			return nil, exitClassf(10, "--include-root cannot be combined with root: a drive or share root has no single folder name to carry as a prefix")
		case o.cred.given() && !o.sec:
			return nil, exitClassf(10, "a password seals the backup, which needs sec: filedo backup <source> sec pe:<VAR>")
		}
	} else if o.sec || o.keepZip || o.keepMonthly || o.root || o.includeRoot || o.skipLinks || o.hash {
		return nil, exitClassf(10, "sec, keep-zip, keep-monthly, root, --include-root, skip-links and --hash are backup words; restore finds out by itself whether the archive is sealed")
	}
	return o, nil
}

// backupCredentialWord reports whether t is a password source. `p:\..` and
// `p:/..` are paths on drive P: wherever they stand (FDSEC-BEHAVIOUR section
// 8.2), and while the source is still missing, `k:\..` is drive K: too - the
// source comes first, so a drive spelled there is the source.
func backupCredentialWord(t string, sourceMissing bool) bool {
	if !isCredentialToken(t) {
		return false
	}
	if strings.HasPrefix(t, "p:") {
		return fdsecCredentialToken(t)
	}
	driveShaped := len(t) >= 3 && t[1] == ':' && (t[2] == '\\' || t[2] == '/')
	return !(sourceMissing && driveShaped)
}

// handleBackupCommand is `filedo backup ..`, `filedo backup verify ..` and
// `filedo backup set ..`.
func handleBackupCommand(args []string, hl *HistoryLogger) error {
	if isBackupSetLine(args) {
		return handleBackupSetCommand(args[1:], hl)
	}
	if len(args) > 0 && strings.EqualFold(args[0], "verify") {
		if rerr := refuseUnsupportedResume("backup verify", activeResume()); rerr != nil {
			beginRun(runActs, "backup verify", "", append([]string{"backup"}, args...))
			return rerr
		}
		return handleBackupVerifyCommand(args[1:], hl)
	}
	o, err := parseBackupArgs("backup", args)
	target := ""
	if o != nil {
		target = o.src
	}
	hl.SetCommand("backup", target, "backup")
	beginRun(runActs, "backup", target, append([]string{"backup"}, args...))
	if perr := refusePlanOutUnsupported("backup"); perr != nil {
		return perr
	}
	if isAtomicMode() {
		return refuseAtomicIrreversible("backup", "backup archive creation already stages writes via partial files, and retention pruning cannot be rolled back")
	}
	restoreModes, rmErr := applyPendingRunModes("backup")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	return backupOffendingFile(runBackup(o, hl))
}

// handleRestoreCommand is `filedo restore ..`.
func handleRestoreCommand(args []string, hl *HistoryLogger) error {
	o, err := parseBackupArgs("restore", args)
	target := ""
	if o != nil {
		target = o.src
	}
	hl.SetCommand("restore", target, "restore")
	beginRun(runActs, "restore", target, append([]string{"restore"}, args...))
	if perr := validatePlanOutForNonCD("restore"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("restore")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	return runRestore(o, hl)
}

// backupStopped is the error a stop ends either verb with: the verdict is
// Stopped and nothing is left under a final name (spec 3.7).
func backupStopped(what string) error {
	fmt.Printf("\nStopped: %s\n", what)
	return fmt.Errorf("%w: %s", errRunStopped, what)
}

// producedHash carries a SHA-256 digest and byte size already computed during
// a verified write so callers do not re-read the output file just to report it.
type producedHash struct {
	sum  [sha256.Size]byte
	size int64
	ok   bool
}

// recordProducedArchiveHash emits data.sha256, data.algorithm and data.sizeBytes
// for a single produced archive file. Multi-file runs (such as sec + keep-zip)
// omit these fields so one digest never reads as the hash of the whole set.
func recordProducedArchiveHash(path string, cached producedHash, multiFile bool) error {
	if multiFile {
		return nil
	}
	sum, size := cached.sum, cached.size
	if !cached.ok {
		var err error
		sum, size, err = hashFileBufferedSHA256(context.Background(), path)
		if err != nil {
			return fmt.Errorf("could not compute sha256 of %s: %w", path, err)
		}
	}
	runSetData(map[string]interface{}{
		"sha256":    hex.EncodeToString(sum[:]),
		"algorithm": "sha256",
		"sizeBytes": size,
	})
	return nil
}

// backupIsRoot reports whether a folder is the root of a volume or a share,
// by spelling and then by identity.
func backupIsRoot(p string) bool {
	if wipeRootBySpelling(p) != "" {
		return true
	}
	id, err := pathIdentityOf(p)
	return err == nil && id.IsVolumeRoot()
}

// backupSourceName is the name a backup records and is named after: the
// folder's own name, `D-drive` for a drive root, the share's name for a share
// root.
func backupSourceName(abs string, root bool) string {
	if root {
		if v := filepath.VolumeName(abs); len(v) == 2 && v[1] == ':' {
			return strings.ToUpper(v[:1]) + "-drive"
		}
		if parts := splitNonEmpty(strings.TrimPrefix(abs, `\\`)); len(parts) >= 2 {
			return parts[1]
		}
		return "share"
	}
	return filepath.Base(abs)
}

func runBackup(o *backupOpts, hl *HistoryLogger) error {
	if err := refuseRawDeviceOrAbs(o.src); err != nil {
		return err
	}
	if o.haveTo {
		if err := refuseRawDeviceOrAbs(o.to); err != nil {
			return err
		}
	}
	src := deviceRootPath(o.src)
	abs, err := fsx.Abs(src)
	if err != nil {
		return err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return fmt.Errorf("the source %s cannot be read: %w", abs, err)
	}
	if !fi.IsDir() {
		return backupSourceRefused("%s is a file: backup packs a folder, a drive or a network folder; one file is protected with: filedo \"%s\" secure", abs, abs)
	}
	if fdsecRefusedReparse(abs) {
		return backupSourceRefused("%s is a junction or a symbolic link: back up the folder it points to", abs)
	}
	root := backupIsRoot(abs)
	switch {
	case root && isSystemVolumeRoot(abs):
		return backupSourceRefused("%s is the drive Windows runs from: a whole system drive is not backed up (files Windows holds open cannot be copied consistently) - back up the folders you need, such as your user folder", abs)
	case root && o.includeRoot:
		return backupSourceRefused("--include-root cannot be used on %s: a drive or share root has no single folder name to carry as a prefix", abs)
	case root && !o.root:
		return backupSourceRefused("%s is the root of a drive or a share: add the word root to back it up whole - the size is shown and confirmed before anything is written", abs)
	case !root && o.root:
		return backupSourceRefused("root is for the root of a drive or a share; %s is a folder - drop root", abs)
	}
	name := backupSourceName(abs, root)

	// Where the zip goes: beside the folder, in the current folder for a root,
	// or wherever `to` says (D2). An existing name is never replaced.
	zipName := name + "-" + time.Now().Format("0601021504") + ".zip"
	outDir := filepath.Dir(abs)
	if root {
		if outDir, err = os.Getwd(); err != nil {
			return err
		}
	}
	zipPath := filepath.Join(outDir, zipName)
	var gen *backupGen
	var keep *backupKeep
	// auto is the slot of an automatic dated name outside a set; an explicit
	// `to <file>` has none and is never renamed (item Z.6).
	var auto *backupDated
	autoDir := ""
	if !o.haveTo {
		autoDir = outDir
	}
	if o.gen > 0 {
		// A numbered set (SP-0208): the folder is `to`, or the default one; the
		// name is <stem>_<NNN> and the number comes from the folder alone.
		if gen, err = backupGenPlan(o, name, outDir); err != nil {
			return err
		}
		zipPath = filepath.Join(gen.dir, backupGenName(gen.stem, gen.number, ".zip"))
	} else if o.keepDays > 0 {
		// Dated retention set (SP-0230): the folder is `to`, or the default one;
		// the name is <stem>-<yyMMddHHmm><ext> in local wall-clock time.
		if keep, err = backupKeepPlan(o, name, outDir); err != nil {
			return err
		}
		zipPath = keep.zipPath
	} else if o.haveTo {
		to, err := fsx.Abs(o.to)
		if err != nil {
			return err
		}
		st, serr := os.Stat(to)
		switch {
		case serr == nil && st.IsDir():
			autoDir = to
		case serr == nil:
			return backupDestinationRefused("%s already exists; a backup never replaces a file - name a folder or a new file", to)
		case errors.Is(serr, os.ErrNotExist):
			if pst, perr := os.Stat(filepath.Dir(to)); perr != nil || !pst.IsDir() {
				return exitClassf(11, "the folder %s does not exist; to names an existing folder, or a new file inside one", filepath.Dir(to))
			}
			zipPath, err = backupZipPath(to, o.sec)
			if err != nil {
				return err
			}
			if filepath.Ext(to) == "" {
				made := zipPath
				if o.sec {
					made = to + fdsecExtension
				}
				fmt.Printf("The name %s has no extension; the backup is written to %s\n", filepath.Base(to), made)
				runData("requestedPath", to)
				runNext(outcomeNext{Hint: fmt.Sprintf("The backup is %s, not %s: a backup name without an extension gets one. Name the file with its extension to choose it.", made, to)})
			}
		default:
			return serr
		}
	}
	if gen == nil && keep == nil && autoDir != "" {
		auto = &backupDated{dir: autoDir, stem: name, now: time.Now(), exts: []string{".zip"}}
		if o.sec && o.keepZip {
			auto.exts = []string{".zip", fdsecExtension}
		} else if o.sec {
			auto.exts = []string{fdsecExtension}
		}
		if auto.seq, err = auto.free(1); err != nil {
			return err
		}
		zipPath = auto.path(auto.seq, ".zip")
	}
	containerPath := strings.TrimSuffix(zipPath, filepath.Ext(zipPath)) + fdsecExtension
	final := zipPath
	if o.sec {
		final = containerPath
	}
	// A numbered or dated-retention set decides this itself (backupGenPlan /
	// backupKeepPlan).
	if gen == nil && keep == nil && (!o.sec || o.keepZip) {
		if _, err := os.Lstat(zipPath); err == nil {
			return backupDestinationRefused("%s already exists; a backup never replaces a file - name another destination with to", zipPath)
		}
	}
	if gen == nil && keep == nil && o.sec {
		if _, err := os.Lstat(containerPath); err == nil {
			return backupDestinationRefused("%s already exists; a backup never replaces a file - name another destination with to", containerPath)
		}
	}
	// A backup written into the folder it packs would pack itself (spec 3.3).
	if inside, err := fsx.Within(filepath.Dir(zipPath), abs); err != nil {
		return err
	} else if inside {
		return backupDestinationRefused("the backup would be written inside %s, the folder it packs; name a place outside it with to", abs)
	}

	runStep("walk", "Listing the files the backup carries")
	// Exclusions are matched as copy matches them (CLI-EVENT-STREAM 0.21 item
	// O); an excluded folder is not entered.
	excludes := newCopyExcludeTracker(o.excludes)
	var exclude func(full, rel string, dir bool) bool
	if excludes.active() {
		exclude = func(full, rel string, dir bool) bool {
			if dir {
				_, ok := excludes.matchDir(full, filepath.Base(full), rel)
				return ok
			}
			_, ok := excludes.matchFile(full, filepath.Base(full), rel)
			return ok
		}
	}
	w, err := backupzip.Walk(abs, backupzip.WalkOptions{
		IsLink: fdsecRefusedReparse, SkipLinks: o.skipLinks, SkipSystem: root, Stop: guardBudgetStop(),
		Workers: workersForPaths(WorkloadMetadataWalk, abs),
		Exclude: exclude, TolerateGone: true, LeaveOutNames: true,
	})
	if errors.Is(err, backupzip.ErrStopped) {
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr("stopped while listing backup files; nothing was written")
		}
		return backupStopped("nothing was written; the source is untouched")
	}
	var linkErr *backupzip.LinkError
	if errors.As(err, &linkErr) {
		return backupSourceRefused("%v", err)
	}
	if err != nil {
		return err
	}
	for _, s := range w.SkippedSystem {
		fmt.Printf("Skipped (a Windows system file, not user data): %s\n", s)
	}
	for _, l := range w.SkippedLinks {
		fmt.Printf("Skipped link (skip-links; what it points to is not in the backup): %s\n", l)
		EmitFindingEvent("info", "Link skipped; what it points to is not in the backup: "+l, map[string]interface{}{"skippedLink": l})
	}
	if n := len(w.SkippedLinks); n > 0 {
		fmt.Printf("%d link(s) left out: this backup is not the whole tree on disk.\n", n)
	}
	if excludes.active() {
		fmt.Printf("Excluded: %s\n", excludes.summaryText())
		excludes.recordOutcome()
	}
	if w.Gone > 0 {
		fmt.Printf("%d entr(ies) removed while the files were listed; they are not in the backup.\n", w.Gone)
	}
	if n := len(w.LeftOut); n > 0 && isDryRun() {
		for _, l := range w.LeftOut {
			fmt.Printf("Would be left out (%s): %s\n", l.Reason, l.Path)
		}
		runNumber("leftOutFiles", n)
	}
	if gerr := refuseGuardrailPreflight("backup", w.Files, w.Bytes, activeGuardrails()); gerr != nil {
		return gerr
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
		if free, ferr := fdsecFreeSpaceFor(filepath.Dir(zipPath)); ferr == nil && free < need {
			return exitClassf(13, "%s has %s free and this backup needs about %s; free some space or name another destination with to", filepath.Dir(zipPath), formatBytes(uint64(free)), formatBytes(uint64(need)))
		}
		runNumber("plannedFiles", w.Files)
		runNumber("plannedBytes", w.Bytes)
		runNumber("plannedTransferBytes", projected)
		runNumber("skippedLinks", len(w.SkippedLinks))
		runNumber("skippedSystem", len(w.SkippedSystem))
		runNumber("files", int64(0))
		runNumber("bytes", int64(0))
		runSetData(map[string]interface{}{
			"dryRun":               true,
			"source":               abs,
			"destination":          final,
			"sealed":               o.sec,
			"keepZip":              o.keepZip,
			"includeRoot":          o.includeRoot,
			"level":                level,
			"undoFeasible":         false,
			"undoStorage":          "none",
			"requiresConfirmation": root && !o.yes,
		})
		fmt.Printf("Dry run (backup): would pack %s file(s) (%s) -> %s; nothing written.\n",
			formatCount(w.Files), formatBytes(uint64(w.Bytes)), final)
		return nil
	}
	if level < 0 {
		runStep("probe", "Choosing the zip density")
		p, err := backupzip.Probe(w, nil, runStopRequested)
		if errors.Is(err, backupzip.ErrStopped) {
			return backupStopped("nothing was written; the source is untouched")
		}
		if err != nil {
			return err
		}
		level, saving = p.Level, p.ChosenSaving()
		note := ""
		if p.TimedOut {
			note = "; the 10 s probe ended before every level was tried"
		}
		fmt.Printf("density: level %d (probe %.1f s, %d files, saving %.0f %%%s)\n", level, p.Seconds, p.Files, saving, note)
		runNumber("probeSeconds", p.Seconds)
	} else {
		fmt.Printf("density: level %d (named with level; no probe)\n", level)
	}
	if saving < 0 || level == 0 {
		saving = 0
	}

	// The estimate, and the space it needs: the zip, and with sec the
	// container beside it until the zip is removed (spec 3.5).
	projected := int64(float64(w.Bytes)*(1-saving/100)) + int64(len(w.Entries))*256 + 4096
	need := projected
	if o.sec {
		need = 2*projected + 64<<10
	}
	fmt.Printf("estimate: %s files, %s, about %s written to %s\n", formatCount(w.Files), formatBytes(uint64(w.Bytes)), formatBytes(uint64(need)), final)
	if free, ferr := fdsecFreeSpaceFor(filepath.Dir(zipPath)); ferr == nil && free < need {
		return exitClassf(13, "%s has %s free and this backup needs about %s; free some space or name another destination with to", filepath.Dir(zipPath), formatBytes(uint64(free)), formatBytes(uint64(need)))
	}

	// Consent for a whole drive or share, after the estimate (D6); y skips
	// the question, never a check above.
	if root && !o.yes {
		if jsonOutputMode {
			return refuseInteractivePrompt("backing up a whole drive or share requires confirmation", "y")
		}
		fmt.Printf("Back up the whole of %s into %s? (y/N): ", abs, final)
		line, rerr := readConsoleLine()
		if rerr != nil {
			return backupSourceRefused("backing up a whole drive or share needs a confirmation: nobody could answer the question, nothing was written - pass y to go ahead without it")
		}
		if ans := strings.ToLower(strings.TrimSpace(line)); ans != "y" && ans != "yes" {
			fmt.Println("Cancelled: nothing was written.")
			hl.SetResult("backup", "cancelled")
			return nil
		}
	}

	// The credential is asked last, after every check: a refusal that comes
	// after the password was typed wastes a secret (FDSEC-BEHAVIOUR section 8.1).
	var cred fdsec.Credential
	if o.sec {
		cred, err = resolveCredential(o.cred, true, "Password (no echo; empty = obfuscation only, no secrecy): ")
		if err != nil {
			return err
		}
		if len(cred) == 0 {
			fmt.Println("Note: the password is EMPTY - the sealed backup is obfuscation only, with no secrecy: anyone can open it.")
		}
	}

	// A numbered or dated-retention backup is built under a partial name and
	// published only after it is verified, so a partial an earlier run left
	// when it died is cleared first - this run's own names only (SP-0208, SP-0230).
	resumeMode := isResumeMode()
	resetMode := isResetMode()
	if resumeMode || resetMode {
		sweepExpiredCheckpoints()
	}
	backupCPKey := canonicalResumePath(abs) + "\x00" + canonicalResumePath(o.to) + "\x00" + fmt.Sprintf("lvl=%d;sec=%v;gen=%d;kd=%d;stem=%s;incroot=%v", o.level, o.sec, o.gen, o.keepDays, o.stem, o.includeRoot)
	backupCPPath, _ := checkpointPath("backup", backupCPKey)

	type backupCheckpointState struct {
		Schema        string                     `json:"schema"`
		Version       int                        `json:"version"`
		SourcePath    string                     `json:"sourcePath"`
		TargetZipPath string                     `json:"targetZipPath"`
		PartialPath   string                     `json:"partialPath"`
		Level         int                        `json:"level"`
		Sealed        bool                       `json:"sealed"`
		Entries       map[string]fileFingerprint `json:"entries"`
		UpdatedAt     time.Time                  `json:"updatedAt"`
	}
	const (
		backupCheckpointSchema  = "filedo.backup-checkpoint"
		backupCheckpointVersion = 1
	)

	if resetMode && backupCPPath != "" {
		var oldCP backupCheckpointState
		if lerr := loadCheckpointJSON(backupCPPath, &oldCP); lerr == nil && oldCP.PartialPath != "" && fsx.IsPartialName(oldCP.PartialPath) {
			_ = os.Remove(oldCP.PartialPath)
		}
		removeCheckpoint(backupCPPath)
	}

	var priorZipPath string
	validReuse := make(map[string]bool)
	packedFPs := make(map[string]fileFingerprint)
	var packedFPMu sync.Mutex
	if resumeMode && !resetMode && backupCPPath != "" {
		var st backupCheckpointState
		if lerr := loadCheckpointJSON(backupCPPath, &st); lerr == nil &&
			st.Schema == backupCheckpointSchema &&
			st.Version == backupCheckpointVersion &&
			!st.UpdatedAt.IsZero() &&
			checkpointNow().Sub(st.UpdatedAt) <= checkpointRetention &&
			st.PartialPath != "" {
			if st.TargetZipPath != "" && gen == nil && keep == nil && !o.haveTo {
				zipPath = st.TargetZipPath
				if auto != nil {
					if at, seq, ok := backupDatedParse(filepath.Base(zipPath), name, ".zip"); ok {
						auto.dir, auto.now, auto.seq = filepath.Dir(zipPath), at, seq
					} else {
						auto = nil
					}
				}
				containerPath = strings.TrimSuffix(zipPath, filepath.Ext(zipPath)) + fdsecExtension
				final = zipPath
				if o.sec {
					final = containerPath
				}
			}
			if _, serr := os.Stat(st.PartialPath); serr == nil {
				for _, e := range w.Entries {
					if e.Dir {
						continue
					}
					fp, ok := st.Entries[e.Rel]
					if !ok {
						continue
					}
					if reason := verifyFileFingerprint(e.Path, nil, fp); reason == "" {
						validReuse[e.Rel] = true
						packedFPs[e.Rel] = fp
					}
				}
				if len(validReuse) > 0 {
					stagedPrior := fsx.PartialName(zipPath + ".prior")
					_ = os.Remove(stagedPrior)
					if rerr := os.Rename(st.PartialPath, stagedPrior); rerr == nil {
						priorZipPath = stagedPrior
					} else {
						priorZipPath = st.PartialPath
					}
				}
			}
		} else if !errors.Is(lerr, os.ErrNotExist) {
			removeCheckpoint(backupCPPath)
		}
	}
	if priorZipPath != "" {
		defer os.Remove(priorZipPath)
	}
	if gen != nil {
		gen.livePrior = priorZipPath
	}
	if keep != nil {
		keep.livePrior = priorZipPath
	}

	if gen != nil || keep != nil {
		var partials []string
		if priorZipPath == "" || !strings.EqualFold(priorZipPath, fsx.PartialName(zipPath)) {
			partials = append(partials, fsx.PartialName(zipPath))
		}
		if o.sec {
			partials = append(partials, fsx.PartialName(containerPath))
		}
		for _, p := range partials {
			if err := backupGenClearPartial(p); err != nil {
				return err
			}
		}
		if o.sec {
			// The temporary siblings of a seal that died: a file another run still
			// holds open cannot be removed, so a live run's is never taken.
			removeFdsecPartials(fsx.PartialName(containerPath))
		}
	}

	runStep("pack", "Packing the zip")
	tracker := NewProgressTracker(w.Files, w.Bytes)
	// What actually went into the zip: a busy file left out, or a file read at
	// its size of now rather than the walk's, makes the walk's totals wrong for
	// the read-back (CLI-EVENT-STREAM 0.21 item P).
	var packedFiles, packedBytes atomic.Int64
	packOpts := backupzip.PackOptions{
		Level: level, Name: name, IncludeRoot: o.includeRoot, RootModTime: fi.ModTime(), Stop: guardBudgetStop(), Keep: o.sec || gen != nil || keep != nil || auto != nil,
		Workers:      workersForPaths(WorkloadBackupCPU, abs, filepath.Dir(zipPath)),
		ReadWorkers:  workersForPaths(WorkloadCPURead, abs),
		BufferSize:   scaledBufferSize(1<<20, 4<<20, 64<<10),
		PriorZipPath: priorZipPath,
		ReuseEntry: func(rel string) bool {
			return validReuse[rel]
		},
		KeepPartialOnStop: !o.sec,
		LeaveOut:          true,
		RetryDelay:        backupRetryDelay,
		OnEntryPacked: func(e backupzip.Entry) {
			if e.Dir {
				return
			}
			packedFiles.Add(1)
			packedBytes.Add(e.Size)
			if fp, ferr := computeFileFingerprint(e.Path, nil); ferr == nil {
				packedFPMu.Lock()
				packedFPs[e.Rel] = fp
				packedFPMu.Unlock()
			}
		},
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
			vWorkers := workersForPaths(WorkloadCPURead, partialPath)
			if verr := backupzip.VerifyParallel(partialPath, packedFiles.Load(), packedBytes.Load(), vWorkers, runStopRequested); verr != nil {
				if errors.Is(verr, backupzip.ErrVerify) {
					return recordedDefect(reasonVerifyMismatch, verr.Error(), map[string]interface{}{"path": partialPath})
				}
				return verr
			}
			zipHash = producedHash{sum: sum, size: size, ok: true}
			return nil
		}
	}
	res, err := backupzip.Pack(zipPath, w, packOpts)
	res.LeftOut = append(res.LeftOut, w.LeftOut...)
	if err != nil {
		if !o.sec && res.PartialPath != "" && res.Files > 0 && backupCPPath != "" {
			packedFPMu.Lock()
			savedEntries := make(map[string]fileFingerprint, len(packedFPs))
			for k, v := range packedFPs {
				savedEntries[k] = v
			}
			packedFPMu.Unlock()
			_ = saveCheckpointJSON(backupCPPath, backupCheckpointState{
				Schema:        backupCheckpointSchema,
				Version:       backupCheckpointVersion,
				SourcePath:    abs,
				TargetZipPath: zipPath,
				PartialPath:   res.PartialPath,
				Level:         level,
				Sealed:        o.sec,
				Entries:       savedEntries,
				UpdatedAt:     checkpointNow().UTC(),
			})
			recordResumeNext("Re-run backup with --resume to skip unchanged already-packed files and finish the archive.")
		}
		if errors.Is(err, backupzip.ErrStopped) {
			if guardTimeBudgetExpired() && !runStopRequested() {
				return guardBudgetErr(fmt.Sprintf("packed %d of %d file(s)", res.Files, w.Files))
			}
			if res.PartialPath != "" {
				return backupStopped("partial backup progress saved; re-run with --resume to continue")
			}
			return backupStopped("nothing was written; the source is untouched")
		}
		return err
	}
	removeCheckpoint(backupCPPath)
	fmt.Println()
	backupReportPack(res)
	runNumber("files", res.Files)
	runNumber("bytes", res.Bytes)
	runNumber("level", level)
	if res.ResumedFiles > 0 {
		runNumber("resumedFiles", res.ResumedFiles)
		runData("resumed", true)
	}
	wantHash := o.hash || isVerifiedMode()
	if !o.sec && (gen != nil || keep != nil) && len(res.LeftOut) > 0 {
		return backupFinishIncompletePlainWithHash(res, abs, level, gen, keep, wantHash, zipHash, hl)
	}
	if !o.sec && gen != nil {
		return backupGenFinishPlainWithHash(res, abs, level, gen, wantHash, zipHash, hl)
	}
	if !o.sec && keep != nil {
		return backupKeepFinishPlainWithHash(res, abs, level, keep, wantHash, zipHash, hl)
	}
	if !o.sec {
		if auto != nil {
			if runStopRequested() {
				os.Remove(res.Path)
				return backupStopped("nothing was written; the source is untouched")
			}
			if err := auto.publish(backupDatedMove{res.Path, ".zip"}); err != nil {
				return err
			}
			res.Path = auto.path(auto.seq, ".zip")
		}
		runNumber("archiveBytes", res.Size)
		runArtifact("archive", res.Path)
		runData("format", "zip")
		var hashErr error
		if wantHash {
			hashErr = recordProducedArchiveHash(res.Path, zipHash, false)
		}
		recordReceiptFileFromDisk("archived", abs, res.Path, isVerifiedMode())
		fmt.Printf("%s %s -> %s (level %d, %s files, %s -> %s%s)\n", backupOKWord(res), abs, res.Path, level, formatCount(res.Files), formatBytes(uint64(res.Bytes)), formatBytes(uint64(res.Size)), zipFormatNote(res.Path))
		hl.SetResult("archive", res.Path)
		if ierr := backupIncompleteErr(res, res.Path); ierr != nil {
			if hashErr != nil {
				EmitFindingEvent("warning", hashErr.Error(), map[string]interface{}{"path": res.Path})
			}
			return ierr
		}
		return hashErr
	}
	return backupSeal(res, zipPath, containerPath, cred, o, gen, keep, auto, hl)
}

// backupZipPath keeps the zip's sealed name usable by restore, including when
// the requested output is the final .fd-sec name rather than the zip name. A
// plain zip may also end in one of backupzip.ZipExtensions (.apks, .jar, ..): it
// is a zip under another name and is kept as written (FILEDO-0360). A sealed
// backup keeps .zip for the zip inside, which is the name restore expects there.
func backupZipPath(path string, sealed bool) (string, error) {
	ext := filepath.Ext(path)
	switch {
	case ext == "":
		return path + ".zip", nil
	case strings.EqualFold(ext, ".zip"):
		return path, nil
	case !sealed && backupzip.IsZipExtension(ext):
		return path, nil
	case sealed && strings.EqualFold(ext, fdsecExtension):
		return strings.TrimSuffix(path, ext) + ".zip", nil
	case sealed && backupzip.IsZipExtension(ext):
		return "", backupDestinationRefused("a sealed backup filename must end in .zip or .fd-sec; %s is for a plain zip, without sec", ext)
	default:
		return "", backupDestinationRefused("a backup filename must end in .zip%s (a plain zip may also end in %s)",
			map[bool]string{true: " or .fd-sec when sealing", false: ""}[sealed], strings.Join(backupzip.ZipExtensions[1:], " "))
	}
}

// zipFormatNote names the format of a finished archive in its answer line when
// the file does not say so itself: a zip under another extension is still a zip
// (FILEDO-0360). It is empty for a plain .zip and for a sealed container.
func zipFormatNote(path string) string {
	ext := filepath.Ext(path)
	if strings.EqualFold(ext, ".zip") || !backupzip.IsZipExtension(ext) {
		return ""
	}
	return ", ZIP format"
}

// backupSeal seals the finished zip into one container (spec 3.5): the
// container goes through a temporary name and the read-back of
// fdsec.PackFile, and the zip is removed only after that proof, unless
// keep-zip asked to keep it (FDSEC-BEHAVIOUR 1.9 section 21 item 1).
func backupSeal(res backupzip.PackResult, zipPath, containerPath string, cred fdsec.Credential, o *backupOpts, gen *backupGen, keep *backupKeep, auto *backupDated, hl *HistoryLogger) error {
	runStep("seal", "Sealing the zip into a .fd-sec container")
	dropZip := func() {
		os.Remove(res.Path)
	}
	zfi, err := os.Stat(res.Path)
	if err != nil {
		dropZip()
		return err
	}
	meta := fdsecMetadataFromStat(zfi)
	// The sealed name is the zip's own, never the partial name it waited under.
	meta.Name = filepath.Base(zipPath)
	// A numbered generation or dated-retention set is sealed under a partial name
	// of its own before moving into place (backupGenCommit / backupKeepCommit).
	sealPath := containerPath
	staged := gen != nil || keep != nil || auto != nil
	if staged {
		sealPath = fsx.PartialName(containerPath)
	}
	removeCleanup := globalInterruptHandler.AddCleanup(func() {
		if globalInterruptHandler.IsForceExit() {
			removeFdsecPartials(sealPath)
			if staged {
				os.Remove(sealPath)
			}
			os.Remove(res.Path)
		}
	})
	defer removeCleanup()
	removeOldFdsecPartials(sealPath)
	var sealHash producedHash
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
	info, err := fdsec.PackFile(sealPath, res.Path, meta, cred, fdsec.Params{}, newFdsecTracker("seal", zfi.Size()), fdsecStreamStop(), rbOpt)
	if fdsecStopped(err) {
		dropZip()
		return backupStopped(fdsecEndProgress() + "no container was written, and the unsealed zip was removed")
	}
	if err != nil {
		dropZip()
		return err
	}
	if auto != nil {
		if runStopRequested() {
			os.Remove(sealPath)
			dropZip()
			return backupStopped("no container was written, and the unsealed zip was removed")
		}
		moves := []backupDatedMove{{sealPath, fdsecExtension}}
		if o.keepZip {
			moves = append(moves, backupDatedMove{res.Path, ".zip"})
		}
		if err := auto.publish(moves...); err != nil {
			dropZip()
			return err
		}
		containerPath = auto.path(auto.seq, fdsecExtension)
		if o.keepZip {
			res.Path = auto.path(auto.seq, ".zip")
		} else {
			dropZip()
		}
	} else if o.keepZip {
		if err := renameNoReplaceWithLockRetry(nil, res.Path, zipPath); err != nil {
			dropZip()
			return fmt.Errorf("the sealed backup was written to %s, but the requested zip could not be kept: %w", containerPath, err)
		}
		res.Path = zipPath
	} else {
		dropZip()
	}
	// The container stands complete under its partial name: commit and retire.
	// An incomplete one of a set goes to the set's incomplete name instead and
	// retires nothing (CLI-EVENT-STREAM 0.21 item Q).
	incompleteSet := len(res.LeftOut) > 0 && (gen != nil || keep != nil)
	retired := false
	if incompleteSet {
		containerPath = backupIncompletePath(gen, keep)
		if cerr := backupCommitIncomplete(sealPath, containerPath, removeCleanup); cerr != nil {
			return cerr
		}
	}
	if gen != nil && !incompleteSet {
		var cerr error
		if retired, cerr = backupGenCommit(sealPath, gen, removeCleanup); cerr != nil {
			return cerr
		}
	}
	if keep != nil && !incompleteSet {
		if cerr := backupKeepCommit(sealPath, keep, removeCleanup); cerr != nil {
			return cerr
		}
		containerPath = keep.finalPath
	}
	secrecy := "encrypted"
	if len(cred) == 0 {
		secrecy = "obfuscation only - NO SECRECY (empty password)"
	}
	runNumber("archiveBytes", info.TotalLen)
	runArtifact("archive", containerPath)
	var hashErr error
	if o.hash || isVerifiedMode() {
		hashErr = recordProducedArchiveHash(containerPath, sealHash, o.keepZip)
	}
	recordReceiptFileFromDisk("archived", o.src, containerPath, true)
	if gen != nil && !incompleteSet {
		backupGenReport(gen, retired)
		fmt.Printf("%s%s\n", fdsecEndProgress(), backupGenNote(gen, retired))
	}
	var retireErr error
	if keep != nil && !incompleteSet {
		kRetired, kKept, kMonthly, rerr := backupKeepRetire(keep)
		retireErr = rerr
		fmt.Printf("%s%s\n", fdsecEndProgress(), backupKeepNote(keep, kRetired, kKept, kMonthly))
	}
	if incompleteSet {
		fmt.Printf("%sThe incomplete backup stands outside the set; nothing was retired.\n", fdsecEndProgress())
	} else {
		backupDropIncomplete(gen, keep)
		backupClearPartials(gen, keep)
	}
	fmt.Printf("%s%s -> %s (sealed, suite 1, %s; %s files, %s -> container %s)\n", fdsecEndProgress(), backupOKWord(res), containerPath, secrecy, formatCount(res.Files), formatBytes(uint64(res.Bytes)), formatBytes(uint64(info.TotalLen)))
	if o.keepZip {
		runArtifact("zip", res.Path)
		recordReceiptFileFromDisk("archived", o.src, res.Path, isVerifiedMode())
		fmt.Printf("The zip was kept, as asked: %s - it is NOT protected; anyone who has it can open it.\n", res.Path)
		hl.SetResult("zip", res.Path)
	}
	hl.SetResult("archive", containerPath)
	hl.SetResult("secrecy", secrecy)
	if ierr := backupIncompleteErr(res, containerPath); ierr != nil {
		if hashErr != nil {
			EmitFindingEvent("warning", hashErr.Error(), map[string]interface{}{"path": containerPath})
		}
		return ierr
	}
	if retireErr != nil {
		if hashErr != nil {
			EmitFindingEvent("warning", hashErr.Error(), map[string]interface{}{"path": containerPath})
		}
		return retireErr
	}
	return hashErr
}

// errNotBackupZip is a container that opened and holds something other than a
// zip: restore refuses it by name before writing, never printing the sealed
// name (FDSEC-BEHAVIOUR 1.9 section 21 item 3).
var errNotBackupZip = errors.New("the file sealed in the container is not a backup zip")

// backupContainerClass gives a container that did not open its unified class:
// 20, 21 or 22; every other error keeps rule 11's (FDSEC-BEHAVIOUR 2.0 section 21/24).
func backupContainerClass(err error) {
	if errors.Is(err, fdsec.ErrCredentialOrTamper) || errors.Is(err, fdsec.ErrDamaged) || errors.Is(err, fdsec.ErrUnsupported) {
		fdsecSetExit(err)
	}
}

func runRestore(o *backupOpts, hl *HistoryLogger) error {
	if err := refuseRawDeviceOrAbs(o.src); err != nil {
		return err
	}
	if strings.ContainsAny(filepath.Base(o.src), "*?") {
		return exitClassf(10, "restore takes one archive, never a mask")
	}
	path, err := fsx.Abs(o.src)
	if err != nil {
		return err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("the archive %s cannot be read: %w", path, err)
	}
	if fi.IsDir() {
		return exitClassf(10, "%s is a folder: restore takes a backup .zip or .fd-sec file", path)
	}
	sealed := strings.EqualFold(filepath.Ext(path), fdsecExtension)
	if !sealed && o.cred.given() {
		return exitClassf(10, "%s is a plain zip and needs no password; drop the password", path)
	}
	parent, exact, err := restoreDestination(o)
	if err != nil {
		return err
	}
	if o.del && !o.yes && jsonOutputMode {
		return refuseInteractivePrompt("deleting the backup archive after restore requires confirmation", "y")
	}
	if o.permanent {
		if aerr := refuseAtomicWithPermanent("restore"); aerr != nil {
			return aerr
		}
	} else if !o.intoExisting && envNoRecycle() {
		// into-existing replaces and deletes nothing, and refuses an explicit
		// --permanent, so the agent default must not set it there (FILEDO-1749).
		o.permanent = true
	}
	if o.del && !o.intoExisting && !o.permanent && !isDryRun() {
		volRoot, _ := volumeRootForUndoPath(path)
		ok, reason, perr := checkRecyclePreflight(map[string]int64{volRoot: fi.Size()})
		if perr != nil {
			return perr
		}
		if !ok {
			return undoPreflightRefusal(reason, "pass --permanent to restore and delete the archive permanently without undo")
		}
		if isAtomicMode() {
			if lerr := probeAtomicFileLock(path, true); lerr != nil {
				recordAtomicPreflightFailure(path, lerr)
				return lerr
			}
		}
	}
	if o.intoExisting {
		return runRestoreIntoExisting(o, path, fi, sealed, hl)
	}
	if parent == "" {
		parent = filepath.Dir(path)
	}

	if isDryRun() {
		return runRestoreDryRun(path, fi, parent, exact, sealed, o)
	}

	zipPath := path
	if sealed {
		tmp, err := restoreUnseal(path, parent, o)
		if err != nil {
			return err
		}
		// Registered before the reader below is closed, so it runs after it:
		// an open file cannot be removed on Windows.
		defer os.Remove(tmp)
		zipPath = tmp
	}
	// An insecure name is reported by the reader under GODEBUG
	// zipinsecurepath=0 with the archive still open; the screening below
	// refuses it in its own words.
	zr, err := openZip(zipPath)
	if err != nil {
		return zipOpenError(path, err, "; nothing was written")
	}
	defer zr.Close()
	entries, err := backupzip.ScreenEntries(zr.File)
	if err != nil {
		return defectf("%s: %v", path, err)
	}
	name, includeRoot := backupzip.ParseComment(zr.Comment)
	if includeRoot {
		entries = backupzip.StripRootPrefix(entries, name)
	}
	for _, e := range entries {
		if e.Rel == backupset.ManifestEntryName && !e.Dir {
			fmt.Printf("Note: this is a backup set archive. To put its files back where they came from: filedo backup set restore \"%s\"\n", path)
			break
		}
	}
	if name == "" {
		// A zip FileDO did not write: the folder is named after the archive,
		// through the same name screening as a recorded name.
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if backupzip.SourceName(backupzip.CommentPrefix+name) != name {
			name = "restored"
		}
	}
	dest := exact
	if dest == "" {
		dest = filepath.Join(parent, name)
	}
	origDest := dest
	resumeMode := isResumeMode()
	resetMode := isResetMode()
	if resumeMode || resetMode {
		sweepExpiredCheckpoints()
	}
	type restoreCheckpointState struct {
		Schema             string          `json:"schema"`
		Version            int             `json:"version"`
		ArchivePath        string          `json:"archivePath"`
		DestPath           string          `json:"destPath"`
		PartialPath        string          `json:"partialPath"`
		ArchiveFingerprint fileFingerprint `json:"archiveFingerprint"`
		ExtractedFiles     int64           `json:"extractedFiles"`
		UpdatedAt          time.Time       `json:"updatedAt"`
		runOwner
	}
	const (
		restoreCheckpointSchema  = "filedo.restore-checkpoint"
		restoreCheckpointVersion = 1
	)
	restoreCPPath, _ := checkpointPath("restore", strings.ToLower(canonicalResumePath(path))+"\x00"+strings.ToLower(canonicalResumePath(dest)))
	// An interrupted restore is finished by the same command. Its note names
	// the temporary folder as FileDO's own and proves the archive unchanged;
	// every file already there is read and compared before it is kept.
	if restoreCPPath != "" {
		var st restoreCheckpointState
		if loadCheckpointJSON(restoreCPPath, &st) == nil {
			if st.otherAlive() {
				return st.refusal("restoring to", dest)
			}
			if pinfo, perr := os.Lstat(fsx.PartialName(dest)); !resumeMode && !resetMode && !o.haveConflict && !o.suffix &&
				perr == nil && pinfo.IsDir() && verifyFileFingerprint(path, fi, st.ArchiveFingerprint) == "" {
				fmt.Printf("Continuing the restore that was interrupted: %s\n", fsx.PartialName(dest))
				resumeMode = true
			}
		}
	}
	if resetMode {
		removeCheckpoint(restoreCPPath)
		_ = os.RemoveAll(fsx.PartialName(dest))
	}

	var reuseEmpty, replaceExisting, renamedDest, reusePartial, resumeInPlace bool
	var replaceVolRoot, appliedConflictPolicy string
	var replaceSize int64
	var replaceIsDir bool
	var replaceMtime time.Time
	var replaceMode uint32
	if resumeMode && !resetMode && !o.haveConflict && !o.suffix {
		if restoreCPPath != "" {
			var st restoreCheckpointState
			if lerr := loadCheckpointJSON(restoreCPPath, &st); lerr == nil &&
				st.Schema == restoreCheckpointSchema &&
				st.Version == restoreCheckpointVersion &&
				!st.UpdatedAt.IsZero() &&
				checkpointNow().Sub(st.UpdatedAt) <= checkpointRetention {
				if reason := verifyFileFingerprint(path, fi, st.ArchiveFingerprint); reason != "" {
					fmt.Printf("Archive changed since the interrupted restore (%s); discarding partial restore and starting fresh: %s\n", reason, path)
					_ = os.RemoveAll(fsx.PartialName(dest))
					removeCheckpoint(restoreCPPath)
				} else if pinfo, perr := os.Lstat(fsx.PartialName(dest)); perr == nil && pinfo.IsDir() {
					reusePartial = true
				}
			} else if !errors.Is(lerr, os.ErrNotExist) {
				removeCheckpoint(restoreCPPath)
			}
		}
		if !reusePartial {
			if dstSt, derr := os.Lstat(dest); derr == nil && dstSt.IsDir() && !isInspectReparseLink(dest, dstSt) && !dirIsEmpty(dest) {
				resumeInPlace = true
			}
		}
	}
	if resumeInPlace {
		// Resuming directly into a half-extracted destination folder.
	} else if o.haveConflict {
		res, rerr := resolveRestoreConflict(dest, entries, fi.ModTime(), o, false)
		if rerr != nil {
			return rerr
		}
		if res.skipped {
			runNumber("files", int64(0))
			runNumber("bytes", int64(0))
			switch res.skipReason {
			case "skipped-older":
				runNumber("skippedOlderFiles", int64(1))
			case "skipped-tie":
				runNumber("skippedTieFiles", int64(1))
			default:
				runNumber("keptFiles", int64(1))
			}
			runConflictItem(res.skipKind, dest, "", res.appliedPolicy, res.skipReason)
			runData("conflictPolicy", string(o.conflict))
			runData("destination", dest)
			runData("sourceArchive", path)
			runData("sourceArchiveDisposition", "kept")
			runData("sourceArchiveRemoved", false)
			runData("artifactsRemaining", true)
			recordAtomicSuccess()
			fmt.Printf("Skipped restore (--on-conflict %s, %s): %s; archive untouched.\n",
				string(o.conflict), res.skipReason, dest)
			hl.SetResult("restore", res.skipReason)
			return nil
		}
		dest = res.final
		reuseEmpty = res.reuseEmpty
		replaceExisting = res.replaceExisting
		renamedDest = res.renamed
		replaceVolRoot = res.existingVolRoot
		replaceSize = res.existingSize
		replaceIsDir = res.existingIsDir
		replaceMtime = res.existingMtime
		replaceMode = res.existingMode
		appliedConflictPolicy = res.appliedPolicy
	} else {
		dest, reuseEmpty, err = restorePickFree(dest, o)
		if err != nil {
			return err
		}
		if dest == "" {
			fmt.Println("Cancelled: nothing was written.")
			hl.SetResult("restore", "cancelled")
			return nil
		}
		renamedDest = !strings.EqualFold(dest, origDest)
	}

	if replaceExisting && !o.permanent {
		rbByVol := map[string]int64{replaceVolRoot: replaceSize}
		if o.del {
			archVol, _ := volumeRootForUndoPath(path)
			rbByVol[archVol] += fi.Size()
		}
		ok, reason, perr := checkRecyclePreflight(rbByVol)
		if perr != nil {
			return perr
		}
		if !ok {
			return undoPreflightRefusal(reason, "pass --permanent to replace the existing destination permanently without undo")
		}
		if isAtomicMode() {
			var lerr error
			if replaceIsDir {
				lerr = probeAtomicDirLocks(dest, true)
			} else {
				lerr = probeAtomicFileLock(dest, true)
			}
			if lerr != nil {
				recordAtomicPreflightFailure(dest, lerr)
				return lerr
			}
		}
	}

	files, bytes := backupzip.TotalSize(entries)
	if gerr := refuseGuardrailPreflight("restore", int64(files), int64(bytes), activeGuardrails()); gerr != nil {
		return gerr
	}
	if free, ferr := fdsecFreeSpaceFor(filepath.Dir(dest)); ferr == nil && uint64(free) < bytes+1<<20 {
		return exitClassf(13, "%s has %s free and the archive holds %s; free some space or name another place with to", filepath.Dir(dest), formatBytes(uint64(free)), formatBytes(bytes))
	}
	fmt.Printf("restore: %s files, %s -> %s\n", formatCount(files), formatBytes(bytes), dest)

	// The tree is written under a partial name and renamed into place when it
	// is complete, so a stop or a failure leaves nothing under the final name.
	partial := fsx.PartialName(dest)
	unpackTarget := partial
	if resumeInPlace {
		unpackTarget = dest
	} else if reusePartial {
		if _, serr := os.Stat(partial); serr != nil {
			reusePartial = false
		}
	}
	if !resumeInPlace && !reusePartial {
		if err := os.Mkdir(partial, 0o755); err != nil {
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("cannot create the temporary restore folder %s: it exists already, and an existing folder is never removed; pass --reset to remove it and restore anew", partial)
			}
			return fmt.Errorf("cannot create the temporary restore folder %s: %w", partial, err)
		}
	}
	saveRestoreCP := func(extracted int64) {
		if arcFP, ferr := computeFileFingerprint(path, fi); ferr == nil && restoreCPPath != "" {
			_ = saveCheckpointJSON(restoreCPPath, restoreCheckpointState{
				Schema:             restoreCheckpointSchema,
				Version:            restoreCheckpointVersion,
				ArchivePath:        path,
				DestPath:           dest,
				PartialPath:        partial,
				ArchiveFingerprint: arcFP,
				ExtractedFiles:     extracted,
				UpdatedAt:          checkpointNow().UTC(),
				runOwner:           thisRunOwner(),
			})
		}
	}
	if !resumeInPlace {
		saveRestoreCP(0) // at the start: a killed run has no other chance to leave it
	}
	removeCleanup := globalInterruptHandler.AddCleanup(func() {
		if globalInterruptHandler.IsForceExit() && !resumeInPlace && !reusePartial {
			os.RemoveAll(partial)
		}
	})
	defer removeCleanup()
	runStep("unpack", "Restoring the files")
	tracker := NewProgressTracker(files, int64(bytes))
	restoreWorkers := 1
	if isTurboMode() {
		restoreWorkers = workersForPaths(WorkloadWriteModify, dest)
	}
	var resumedRestoreFiles atomic.Int64
	unpackOpts := backupzip.UnpackOptions{
		Stop:       guardBudgetStop(),
		Workers:    restoreWorkers,
		BufferSize: scaledBufferSize(1<<20, 4<<20, 128<<10),
		Resume:     resumeMode && !resetMode && (reusePartial || resumeInPlace),
		OnEntryResumed: func(_ string, _ int64) {
			resumedRestoreFiles.Add(1)
		},
		Progress: func(f, bb int64) {
			tracker.Update(f, bb)
			tracker.PrintProgress("restore")
		},
	}
	if isVerifiedMode() {
		unpackOpts.VerifyFile = func(p string, sum [sha256.Size]byte, sz int64) error {
			return verifyWrittenFile(context.Background(), p, sum, sz)
		}
	}
	n, b, err := backupzip.Unpack(unpackTarget, entries, unpackOpts)
	if err != nil {
		keepPartial := !resumeInPlace && !isAtomicMode() && n > 0 &&
			!errors.Is(err, backupzip.ErrChecksum) && !errors.Is(err, backupzip.ErrHostileEntry)
		if keepPartial {
			saveRestoreCP(n)
			recordResumeNext("Re-run restore with --resume to continue extracting the remaining files.")
		} else if !resumeInPlace {
			os.RemoveAll(partial)
			removeCheckpoint(restoreCPPath)
		} else if errors.Is(err, backupzip.ErrStopped) {
			recordResumeNext("Re-run restore with --resume to continue extracting the remaining files.")
		}
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr(fmt.Sprintf("restored %d of %d file(s)", n, files))
		}
		switch {
		case errors.Is(err, backupzip.ErrStopped):
			if keepPartial || resumeInPlace {
				return backupStopped(fmt.Sprintf("kept %d restored file(s); re-run with --resume to finish", n))
			}
			return backupStopped("nothing was restored; the archive is untouched")
		case errors.Is(err, backupzip.ErrChecksum), errors.Is(err, backupzip.ErrHostileEntry):
			return defectf("%s: %v; nothing was restored", path, err)
		}
		return err
	}
	if runStopRequested() {
		if !resumeInPlace && !isAtomicMode() && n > 0 {
			saveRestoreCP(n)
			recordResumeNext("Re-run restore with --resume to continue extracting the remaining files.")
			return backupStopped(fmt.Sprintf("kept %d restored file(s); re-run with --resume to finish", n))
		}
		if !resumeInPlace {
			os.RemoveAll(partial)
			removeCheckpoint(restoreCPPath)
			return backupStopped("nothing was restored; the archive is untouched")
		}
		recordResumeNext("Re-run restore with --resume to continue extracting the remaining files.")
		return backupStopped(fmt.Sprintf("kept %d restored file(s); re-run with --resume to finish", n))
	}
	removeCheckpoint(restoreCPPath)

	var preJournal *undoJournalWriter
	var preSeq int
	var preDisplacedBytes int64
	if replaceExisting {
		if !o.permanent {
			absDest := filepath.Clean(dest)
			if a, aerr := fsx.Abs(absDest); aerr == nil {
				absDest = a
			}
			pj, jerr := openUndoJournal(undoRunHeader{
				Operation:    "restore",
				Summary:      fmt.Sprintf("%s -> %s", filepath.Base(path), absDest),
				Undoable:     true,
				Storage:      "recycle-bin",
				PlannedFiles: n,
				PlannedBytes: int64(b),
			})
			if jerr != nil {
				os.RemoveAll(partial)
				return fmt.Errorf("cannot open undo journal: %w", jerr)
			}
			preJournal = pj
			preSeq++
			_ = pj.recordEntry(undoJournalLine{
				Seq:        preSeq,
				Op:         undoOpDelete,
				Phase:      undoPhaseIntent,
				Src:        absDest,
				IsDir:      replaceIsDir,
				Size:       replaceSize,
				Mtime:      formatUndoTime(replaceMtime),
				Mode:       replaceMode,
				FileCount:  1,
				VolumeRoot: replaceVolRoot,
			})
			rec, rerr := recycleWithLockRetry(nil, absDest)
			if rerr != nil {
				_ = pj.recordEntry(undoJournalLine{Seq: preSeq, Op: undoOpDelete, Phase: undoPhaseAborted})
				_ = pj.closeFinish("failed", 0, 0, 0)
				os.RemoveAll(partial)
				return rerr
			}
			_ = pj.recordEntry(undoJournalLine{
				Seq:         preSeq,
				Op:          undoOpDelete,
				Phase:       undoPhaseDone,
				VolumeRoot:  rec.VolumeRoot,
				RecycleInfo: rec.InfoPath,
				RecycleData: rec.DataPath,
			})
			preDisplacedBytes = replaceSize
		} else {
			if rerr := parallelRemoveAll(dest, 1, runStopRequested); rerr != nil {
				os.RemoveAll(partial)
				return rerr
			}
		}
	} else if reuseEmpty {
		// An empty folder of that name is taken over; os.Remove refuses a
		// folder that gained a file meanwhile, and then nothing is replaced.
		if err := removeWithLockRetry(nil, dest); err != nil {
			os.RemoveAll(partial)
			return fmt.Errorf("%s is no longer empty; nothing was replaced and nothing restored: %w", dest, err)
		}
	}
	if !resumeInPlace {
		if err := renameNoReplaceWithLockRetry(nil, partial, dest); err != nil {
			os.RemoveAll(partial)
			if preJournal != nil {
				_ = preJournal.closeFinish("partial", 0, 0, preDisplacedBytes)
				if isAtomicMode() {
					report := performAtomicRollback(preJournal.runID)
					recordAtomicRollbackOutcome(report, preJournal.runID, "recycle-bin")
				}
			}
			return err
		}
	}
	fmt.Println()
	runNumber("files", n)
	runNumber("bytes", b)
	if rf := resumedRestoreFiles.Load(); rf > 0 {
		runNumber("resumedFiles", rf)
		runData("resumed", true)
	}
	if o.haveConflict {
		runData("conflictPolicy", string(o.conflict))
	}
	if renamedDest {
		runNumber("renamedFiles", int64(1))
		runConflictItem("renamed", origDest, dest, string(ConflictRename), "destination existed; restored to numbered path")
	} else if replaceExisting {
		runNumber("replacedFiles", int64(1))
		reason := "replaced existing destination"
		if appliedConflictPolicy == string(ConflictNewer) {
			reason = "replaced older destination"
		}
		runConflictItem("replaced", dest, "", appliedConflictPolicy, reason)
	}
	runArtifact("restored", dest)
	recordReceiptTreeFromDisk("restored", dest, isVerifiedMode())
	runData("restored", dest)
	runData("destination", dest)
	runData("sourceArchive", path)
	runData("sourceArchiveDisposition", "kept")
	runData("sourceArchiveRemoved", false)
	runData("artifactsRemaining", true)
	fmt.Printf("OK %s -> %s (%s files, %s)\n", path, dest, formatCount(n), formatBytes(uint64(b)))
	hl.SetResult("restored", dest)

	deleteArchiveConfirmed := false
	var deletePromptErr error
	if o.del {
		if o.yes {
			deleteArchiveConfirmed = true
		} else {
			if jsonOutputMode {
				return refuseInteractivePrompt("deleting the backup archive after restore requires confirmation", "y")
			}
			fmt.Printf("The folder was restored in full. Delete the archive %s? This is a normal delete - the bytes stay recoverable until reused (y/N): ", path)
			line, rerr := readConsoleLine()
			if rerr != nil {
				fmt.Printf("Archive kept (nobody could answer the question): %s\n", path)
				deletePromptErr = confirmDeclinedError("the delete needs a confirmation: nobody could answer the question, the archive was kept - pass y to delete it without one")
			} else if ans := strings.ToLower(strings.TrimSpace(line)); ans == "y" || ans == "yes" {
				deleteArchiveConfirmed = true
			} else {
				fmt.Printf("Archive kept: %s\n", path)
			}
		}
	}
	// Windows deletes or moves no file that is still held open, and the reader
	// holds a plain zip archive: everything was read from it by now.
	if deleteArchiveConfirmed {
		_ = zr.Close()
	}

	if !o.permanent {
		storage := "in-place"
		if deleteArchiveConfirmed || replaceExisting {
			storage = "recycle-bin"
		}
		absDest := filepath.Clean(dest)
		if a, aerr := fsx.Abs(absDest); aerr == nil {
			absDest = a
		}
		var j *undoJournalWriter
		if preJournal != nil {
			j = preJournal
		} else {
			var jerr error
			j, jerr = openUndoJournal(undoRunHeader{
				Operation:    "restore",
				Summary:      fmt.Sprintf("%s -> %s", filepath.Base(path), absDest),
				Undoable:     true,
				Storage:      storage,
				PlannedFiles: n,
				PlannedBytes: int64(b),
			})
			if jerr != nil {
				return fmt.Errorf("cannot open undo journal: %w", jerr)
			}
		}
		var lines []undoJournalLine
		seq := preSeq
		var affectedFiles, affectedBytes int64
		displacedBytes := preDisplacedBytes
		_ = fsx.Walk(absDest, func(p string, info os.FileInfo, werr error) error {
			if werr != nil || info == nil {
				return nil
			}
			cleanP := filepath.Clean(p)
			if info.IsDir() {
				if reuseEmpty && strings.EqualFold(cleanP, absDest) {
					return nil
				}
				seq++
				lines = append(lines, undoJournalLine{
					Kind:  undoJournalEntry,
					Seq:   seq,
					Op:    undoOpCreateDir,
					Phase: undoPhaseDone,
					Dst:   cleanP,
					IsDir: true,
				})
				return nil
			}
			if info.Mode().IsRegular() {
				seq++
				sz := info.Size()
				lines = append(lines, undoJournalLine{
					Kind:      undoJournalEntry,
					Seq:       seq,
					Op:        undoOpCreate,
					Phase:     undoPhaseDone,
					Src:       path,
					Dst:       cleanP,
					Size:      sz,
					FileCount: 1,
					NewSize:   sz,
					NewMtime:  formatUndoTime(info.ModTime()),
					NewSha256: hashFileHexIfSmall(cleanP, sz),
				})
				affectedFiles++
				affectedBytes += sz
			}
			return nil
		})
		if len(lines) > 0 {
			_ = j.recordEntries(lines)
		}
		actualStorage := "in-place"
		if replaceExisting {
			actualStorage = "recycle-bin"
		}
		if deleteArchiveConfirmed {
			volRoot, _ := volumeRootForUndoPath(path)
			seq++
			_ = j.recordEntry(undoJournalLine{
				Seq:        seq,
				Op:         undoOpDelete,
				Phase:      undoPhaseIntent,
				Src:        path,
				Size:       fi.Size(),
				Mtime:      formatUndoTime(fi.ModTime()),
				Mode:       uint32(fi.Mode().Perm()),
				FileCount:  1,
				VolumeRoot: volRoot,
			})
			rec, rerr := recycleWithLockRetry(nil, path)
			if rerr != nil {
				_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpDelete, Phase: undoPhaseAborted})
				_ = j.closeFinish("partial", affectedFiles, affectedBytes, displacedBytes)
				if isAtomicMode() {
					report := performAtomicRollback(j.runID)
					recordAtomicRollbackOutcome(report, j.runID, actualStorage)
					runNumber("runId", j.runID)
					runData("runId", j.runID)
					if report.RollbackClean {
						clearRunReceiptItems()
						runNumber("files", int64(0))
						runNumber("bytes", int64(0))
						runData("undoable", false)
						runData("storage", "none")
					} else {
						runData("undoable", true)
						runData("storage", actualStorage)
					}
					return rerr
				}
				runNumber("runId", j.runID)
				runData("runId", j.runID)
				runData("undoable", true)
				runData("storage", actualStorage)
				runUndo(true, actualStorage, j.runID)
				return rerr
			}
			_ = j.recordEntry(undoJournalLine{
				Seq:         seq,
				Op:          undoOpDelete,
				Phase:       undoPhaseDone,
				VolumeRoot:  rec.VolumeRoot,
				RecycleInfo: rec.InfoPath,
				RecycleData: rec.DataPath,
			})
			displacedBytes += fi.Size()
			actualStorage = "recycle-bin"
			runNumber("freedBytes", fi.Size())
			runData("sourceArchiveDisposition", "removed")
			runData("sourceArchiveRemoved", true)
			runData("artifactsRemaining", false)
			recordReceiptDeleted("deleted", path, fi.Size())
			fmt.Printf("Archive moved to Recycle Bin (undoable): %s\n", path)
			hl.SetResult("archive", "deleted")
		}
		_ = j.closeFinish("completed", affectedFiles, affectedBytes, displacedBytes)
		runNumber("runId", j.runID)
		runData("runId", j.runID)
		runData("undoable", true)
		runData("storage", actualStorage)
		runUndo(true, actualStorage, j.runID)
		if deletePromptErr == nil {
			recordAtomicSuccess()
		}
		fmt.Printf("run %d: restore can be undone with: filedo undo %d\n", j.runID, j.runID)
		return deletePromptErr
	}

	if deleteArchiveConfirmed {
		if err := removeWithLockRetry(nil, path); err != nil {
			return err
		}
		runNumber("freedBytes", fi.Size())
		runData("sourceArchiveDisposition", "removed")
		runData("sourceArchiveRemoved", true)
		runData("artifactsRemaining", false)
		recordReceiptDeleted("deleted", path, fi.Size())
		fmt.Printf("Archive removed (permanent, cannot be undone): %s\n", path)
		hl.SetResult("archive", "deleted")
	} else {
		fmt.Println("Restored without undo (--permanent/--no-undo).")
	}
	runData("undoable", false)
	runData("storage", "none")
	runUndo(false, "none", 0)
	return deletePromptErr
}

// restoreDestination reads `to`: an existing folder is the place the restored
// folder goes into; a path that does not exist yet, inside an existing
// folder, is the restored folder itself. Without `to` both are empty and the
// folder goes beside the archive (D5).
func restoreDestination(o *backupOpts) (parent, exact string, err error) {
	if !o.haveTo {
		return "", "", nil
	}
	if err := refuseRawDeviceOrAbs(o.to); err != nil {
		return "", "", err
	}
	to, err := fsx.Abs(o.to)
	if err != nil {
		return "", "", err
	}
	st, serr := os.Stat(to)
	switch {
	case serr == nil && st.IsDir():
		return to, "", nil
	case serr == nil:
		return "", "", exitClassf(10, "%s is a file; to names a folder to restore into", to)
	case errors.Is(serr, os.ErrNotExist):
		p := filepath.Dir(to)
		if pst, perr := os.Stat(p); perr != nil || !pst.IsDir() {
			return "", "", exitClassf(11, "the folder %s does not exist; to names an existing folder, or a new folder inside one", p)
		}
		return p, to, nil
	}
	return "", "", serr
}

// restorePickFree applies suffix-or-cancel to a destination that exists and
// is not empty (SP-0009 D2, SP-0198 D7): never merged into, never replaced.
// An empty folder is taken over (reuseEmpty). dest "" means cancelled.
func restorePickFree(dest string, o *backupOpts) (final string, reuseEmpty bool, err error) {
	st, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return dest, false, nil
	}
	if err != nil {
		return "", false, err
	}
	if st.IsDir() && dirIsEmpty(dest) {
		return dest, true, nil
	}
	next := ""
	for i := 1; i < 1000; i++ {
		c := fmt.Sprintf("%s-%d", dest, i)
		_, e1 := os.Lstat(c)
		_, e2 := os.Lstat(fsx.PartialName(c))
		if errors.Is(e1, os.ErrNotExist) && errors.Is(e2, os.ErrNotExist) {
			next = c
			break
		}
	}
	if next == "" {
		return "", false, exitClassf(10, "%s and its first 999 numbered neighbours exist; name another place with to", dest)
	}
	if o.suffix || o.yes {
		return next, false, nil
	}
	if jsonOutputMode {
		return "", false, refuseInteractivePrompt(fmt.Sprintf("%s already exists; a restore never merges or replaces", dest), "suffix")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", false, exitClassf(10, "%s already exists; a restore never merges or replaces - add suffix to restore beside it as %s, or name another place with to", dest, filepath.Base(next))
	}
	fmt.Printf("%s already exists; a restore never merges or replaces. Restore beside it as %s? (y/N): ", dest, filepath.Base(next))
	line, rerr := readConsoleLine()
	if rerr != nil {
		return "", false, exitClassf(10, "%s already exists and nobody could answer the question; add suffix, or name another place with to", dest)
	}
	if ans := strings.ToLower(strings.TrimSpace(line)); ans == "y" || ans == "yes" {
		return next, false, nil
	}
	return "", false, nil
}

func dirIsEmpty(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	return err == io.EOF
}

type restoreConflictResolution struct {
	final           string
	reuseEmpty      bool
	replaceExisting bool
	renamed         bool
	skipped         bool
	skipKind        string
	skipReason      string
	appliedPolicy   string
	existingIsDir   bool
	existingSize    int64
	existingMtime   time.Time
	existingMode    uint32
	existingVolRoot string
}

func restoreArchiveModTime(entries []backupzip.Screened, fallback time.Time) time.Time {
	var newest time.Time
	for _, e := range entries {
		if e.Dir || e.File == nil {
			continue
		}
		mt := e.File.Modified
		if !mt.IsZero() && (newest.IsZero() || mt.After(newest)) {
			newest = mt
		}
	}
	if !newest.IsZero() {
		return newest
	}
	return fallback
}

func resolveRestoreConflict(dest string, entries []backupzip.Screened, archiveFallbackTime time.Time, o *backupOpts, dryRun bool) (restoreConflictResolution, error) {
	st, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return restoreConflictResolution{final: dest}, nil
	}
	if err != nil {
		return restoreConflictResolution{}, err
	}
	if st.IsDir() && dirIsEmpty(dest) {
		return restoreConflictResolution{final: dest, reuseEmpty: true}, nil
	}
	switch o.conflict {
	case ConflictFail:
		if !dryRun {
			runConflictItem("conflict", dest, "", string(ConflictFail), "destination already exists")
			runData("conflictPolicy", string(ConflictFail))
			return restoreConflictResolution{}, conflictError(dest, "")
		}
		return restoreConflictResolution{
			final:         dest,
			skipped:       true,
			skipKind:      "conflict",
			skipReason:    "destination already exists",
			appliedPolicy: string(ConflictFail),
		}, nil

	case ConflictKeep:
		return restoreConflictResolution{
			final:         dest,
			skipped:       true,
			skipKind:      "kept",
			skipReason:    "destination already exists; preserved existing destination",
			appliedPolicy: string(ConflictKeep),
		}, nil

	case ConflictRename:
		chosen, rerr := conflictRenamePath(dest, true, nil)
		if rerr != nil {
			return restoreConflictResolution{}, rerr
		}
		return restoreConflictResolution{
			final:         chosen,
			renamed:       true,
			appliedPolicy: string(ConflictRename),
		}, nil

	case ConflictNewer:
		arcMtime := restoreArchiveModTime(entries, archiveFallbackTime)
		dstMtime := pathLatestModTime(dest, st)
		switch newerCompare(arcMtime, dstMtime) {
		case newerSrcOlder:
			return restoreConflictResolution{
				final:         dest,
				skipped:       true,
				skipKind:      "skipped",
				skipReason:    "skipped-older",
				appliedPolicy: string(ConflictNewer),
			}, nil
		case newerTie:
			return restoreConflictResolution{
				final:         dest,
				skipped:       true,
				skipKind:      "skipped",
				skipReason:    "skipped-tie",
				appliedPolicy: string(ConflictNewer),
			}, nil
		}
		fallthrough

	default: // ConflictReplace or ConflictNewer (strictly newer)
		if err := checkUndoProtectedPath(dest); err != nil {
			return restoreConflictResolution{}, err
		}
		if isInspectReparseLink(dest, st) {
			return restoreConflictResolution{}, &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing to replace reparse point %q", dest),
			}
		}
		sz := st.Size()
		if st.IsDir() {
			if _, tb, cerr := countFolderForUndo(dest); cerr == nil {
				sz = tb
			}
		}
		volRoot, _ := volumeRootForUndoPath(dest)
		return restoreConflictResolution{
			final:           dest,
			replaceExisting: true,
			appliedPolicy:   string(o.conflict),
			existingIsDir:   st.IsDir(),
			existingSize:    sz,
			existingMtime:   st.ModTime(),
			existingMode:    uint32(st.Mode().Perm()),
			existingVolRoot: volRoot,
		}, nil
	}
}

func runRestoreDryRun(path string, fi os.FileInfo, parent, exact string, sealed bool, o *backupOpts) error {
	if parent == "" {
		parent = filepath.Dir(path)
	}
	planOut := activeDryRun().PlanOut
	if sealed && !o.cred.given() {
		runNumber("plannedFiles", int64(1))
		runNumber("plannedBytes", fi.Size())
		runNumber("files", int64(0))
		runNumber("bytes", int64(0))
		data := map[string]interface{}{
			"dryRun":               true,
			"sourceArchive":        path,
			"destinationParent":    parent,
			"sealed":               true,
			"credentialRequired":   true,
			"deleteArchiveAfter":   o.del,
			"undoFeasible":         false,
			"undoStorage":          "none",
			"requiresConfirmation": o.del && !o.yes,
		}
		if exact != "" {
			data["destination"] = exact
		}
		runSetData(data)
		if planOut != "" {
			srcSnap, sErr := snapshotPathOnDisk(path)
			if sErr != nil {
				return sErr
			}
			plan := &OperationPlan{
				SchemaVersion: OperationPlanSchemaVersion,
				Operation:     "restore",
				Verb:          "restore",
				Source:        path,
				Destination:   exact,
				Options: map[string]interface{}{
					"sealed": true,
					"to":     o.to,
					"suffix": o.suffix,
					"del":    o.del,
				},
				Summary: OperationPlanSummary{
					PlannedFiles: 1,
					PlannedBytes: fi.Size(),
				},
				Items: []OperationPlanItem{{Action: "restore", Source: srcSnap}},
			}
			if _, werr := writeOperationPlan(planOut, plan); werr != nil {
				return werr
			}
		}
		fmt.Printf("Dry run (restore): sealed archive %s (%s); credential not supplied, nothing written.\n",
			path, formatBytes(uint64(fi.Size())))
		return nil
	}

	var entries []backupzip.Screened
	var comment string
	if sealed {
		if err := fdsecScreenContainer(path, "restore"); err != nil {
			backupContainerClass(err)
			return err
		}
		cred, err := resolveCredential(o.cred, false, "Password (no echo): ")
		if err != nil {
			return err
		}
		defer clear(cred)
		f, err := openFileWithLockRetry(nil, path)
		if err != nil {
			return err
		}
		defer f.Close()
		c, err := fdsec.Open(f, cred)
		if err != nil {
			backupContainerClass(err)
			return err
		}
		if c.IsTree() {
			return defectf("%s holds a folder rather than a backup archive", path)
		}
		if fi.Size() <= 64<<20 {
			var buf bytes.Buffer
			if _, err := c.Unpack(&buf, fdsecStreamStop()); err != nil {
				backupContainerClass(err)
				return err
			}
			zr, zerr := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
			if zerr != nil {
				return defectf("%s is not a zip archive that can be read (%v); nothing was written", path, zerr)
			}
			backupzip.UseInflater(zr)
			comment = zr.Comment
			entries, err = backupzip.ScreenEntries(zr.File)
			if err != nil {
				return defectf("%s: %v", path, err)
			}
		} else {
			canUndo := !o.permanent
			storage := "in-place"
			undoReason := ""
			if !canUndo {
				storage = "none"
			} else if o.del {
				volRoot, _ := volumeRootForUndoPath(path)
				ok, reason, perr := checkRecyclePreflight(map[string]int64{volRoot: fi.Size()})
				if perr != nil {
					return perr
				}
				if ok {
					storage = "recycle-bin"
				} else {
					canUndo = false
					storage = "none"
					undoReason = reason
				}
			}
			runNumber("plannedFiles", int64(1))
			runNumber("plannedBytes", fi.Size())
			runData("dryRun", true)
			runData("sourceArchive", path)
			runData("sealed", true)
			runData("undoFeasible", canUndo)
			runData("undoStorage", storage)
			if undoReason != "" {
				runData("undoReason", undoReason)
			}
			fmt.Printf("Dry run (restore): verified sealed container %s (%s, storage=%s); nothing written.\n", path, formatBytes(uint64(fi.Size())), storage)
			return nil
		}
	} else {
		zr, err := openZip(path)
		if err != nil {
			return zipOpenError(path, err, "; nothing was written")
		}
		defer zr.Close()
		comment = zr.Comment
		entries, err = backupzip.ScreenEntries(zr.File)
		if err != nil {
			return defectf("%s: %v", path, err)
		}
	}

	name := backupzip.SourceName(comment)
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if backupzip.SourceName(backupzip.CommentPrefix+name) != name {
			name = "restored"
		}
	}
	dest := exact
	if dest == "" {
		dest = filepath.Join(parent, name)
	}
	var conflicts int64
	conflictReason := ""
	origDryDest := dest
	var dryReplaceSize int64
	var dryReplaceVol string
	var dryReplaceExisting bool
	if o.haveConflict {
		res, rerr := resolveRestoreConflict(dest, entries, fi.ModTime(), o, true)
		if rerr != nil {
			return rerr
		}
		if res.skipped {
			if res.skipKind == "conflict" {
				conflicts = 1
				conflictReason = fmt.Sprintf("%s already exists (--on-conflict fail)", dest)
			} else {
				conflictReason = res.skipReason
			}
			runConflictItem(res.skipKind, dest, "", res.appliedPolicy, res.skipReason)
		} else if res.renamed {
			dest = res.final
			runConflictItem("renamed", origDryDest, dest, string(ConflictRename), "would restore to numbered path")
		} else if res.replaceExisting {
			dryReplaceExisting = true
			dryReplaceSize = res.existingSize
			dryReplaceVol = res.existingVolRoot
			runConflictItem("replaced", dest, "", res.appliedPolicy, "would replace existing destination")
		}
	} else if st, lerr := os.Lstat(dest); lerr == nil && (!st.IsDir() || !dirIsEmpty(dest)) {
		next := ""
		for i := 1; i < 1000; i++ {
			cand := fmt.Sprintf("%s-%d", dest, i)
			_, e1 := os.Lstat(cand)
			_, e2 := os.Lstat(fsx.PartialName(cand))
			if errors.Is(e1, os.ErrNotExist) && errors.Is(e2, os.ErrNotExist) {
				next = cand
				break
			}
		}
		if next == "" {
			return exitClassf(10, "%s and its first 999 numbered neighbours exist; name another place with to", dest)
		}
		if o.suffix || o.yes {
			dest = next
		} else {
			conflicts = 1
			conflictReason = fmt.Sprintf("%s already exists; add suffix to restore as %s", dest, filepath.Base(next))
		}
	} else if lerr != nil && !errors.Is(lerr, os.ErrNotExist) {
		return lerr
	}

	files, totalBytes := backupzip.TotalSize(entries)
	if free, ferr := fdsecFreeSpaceFor(filepath.Dir(dest)); ferr == nil && uint64(free) < totalBytes+1<<20 {
		return exitClassf(13, "%s has %s free and the archive holds %s; free some space or name another place with to", filepath.Dir(dest), formatBytes(uint64(free)), formatBytes(totalBytes))
	}

	canUndo := !o.permanent
	storage := "in-place"
	undoReason := ""
	if !canUndo {
		storage = "none"
	} else if o.del || dryReplaceExisting {
		rbByVol := make(map[string]int64)
		if o.del {
			volRoot, _ := volumeRootForUndoPath(path)
			rbByVol[volRoot] += fi.Size()
		}
		if dryReplaceExisting {
			rbByVol[dryReplaceVol] += dryReplaceSize
		}
		ok, reason, perr := checkRecyclePreflight(rbByVol)
		if perr != nil {
			return perr
		}
		if ok {
			storage = "recycle-bin"
		} else {
			canUndo = false
			storage = "none"
			undoReason = reason
		}
	}

	runNumber("plannedFiles", files)
	runNumber("plannedBytes", totalBytes)
	runNumber("plannedTransferBytes", totalBytes)
	runNumber("conflicts", conflicts)
	runNumber("files", int64(0))
	runNumber("bytes", int64(0))
	data := map[string]interface{}{
		"dryRun":               true,
		"sourceArchive":        path,
		"destination":          dest,
		"sealed":               sealed,
		"deleteArchiveAfter":   o.del,
		"conflicts":            conflicts,
		"undoFeasible":         canUndo,
		"undoStorage":          storage,
		"requiresConfirmation": o.del && !o.yes,
	}
	if o.haveConflict {
		data["conflictPolicy"] = string(o.conflict)
	}
	if undoReason != "" {
		data["undoReason"] = undoReason
	}
	if conflictReason != "" {
		data["conflictReason"] = conflictReason
	}
	runSetData(data)
	if !canUndo && !o.permanent && undoReason != "" {
		runNext(outcomeNext{
			AllowOption: "--permanent",
			Hint:        undoReason + "; pass --permanent to restore and delete the archive permanently without undo.",
		})
	}

	if planOut != "" {
		srcSnap, sErr := snapshotPathOnDisk(path)
		if sErr != nil {
			return sErr
		}
		dstSnap, dErr := snapshotPathOnDisk(dest)
		if dErr != nil {
			return dErr
		}
		plan := &OperationPlan{
			SchemaVersion: OperationPlanSchemaVersion,
			Operation:     "restore",
			Verb:          "restore",
			Source:        path,
			Destination:   dest,
			Options: map[string]interface{}{
				"sealed":    sealed,
				"to":        o.to,
				"suffix":    o.suffix,
				"del":       o.del,
				"permanent": o.permanent,
			},
			Summary: OperationPlanSummary{
				PlannedFiles:         files,
				PlannedBytes:         int64(totalBytes),
				PlannedTransferBytes: int64(totalBytes),
				Conflicts:            conflicts,
			},
			Items: []OperationPlanItem{{
				Action:      "restore",
				Source:      srcSnap,
				Destination: &dstSnap,
			}},
		}
		if _, werr := writeOperationPlan(planOut, plan); werr != nil {
			return werr
		}
	}

	fmt.Printf("Dry run (restore): would restore %s file(s) (%s) -> %s; nothing written.\n",
		formatCount(files), formatBytes(totalBytes), dest)
	return nil
}

// restoreUnseal opens a sealed backup and writes the zip inside it under a
// partial name on the destination volume (FDSEC-BEHAVIOUR 1.9 section 21 item
// 3). The zip is complete when this returns: the container's final digest was
// checked. On any failure nothing is left behind.
func restoreUnseal(container, destDir string, o *backupOpts) (string, error) {
	if err := fdsecScreenContainer(container, "restore"); err != nil {
		// A length no container can have is damage, class 4, like unsecure's.
		backupContainerClass(err)
		return "", err
	}
	cred, err := resolveCredential(o.cred, false, "Password (no echo): ")
	if err != nil {
		return "", err
	}
	f, err := openFileWithLockRetry(nil, container)
	if err != nil {
		return "", err
	}
	defer f.Close()
	runStep("unseal", "Opening the sealed backup")
	c, err := fdsec.Open(f, cred)
	if err != nil {
		backupContainerClass(err)
		return "", fdsecHumanizeError(err)
	}
	if c.IsTree() {
		return "", exitClassf(10, "%s holds a folder sealed by secure, not a backup zip: restore it with: filedo \"%s\" unsecure", container, container)
	}
	suffix := make([]byte, 6)
	if _, err := io.ReadFull(rand.Reader, suffix); err != nil {
		return "", err
	}
	tmp := filepath.Join(destDir, fmt.Sprintf("filedo-restore-%x.zip%s", suffix, fsx.PartialSuffix))
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	removeCleanup := globalInterruptHandler.AddCleanup(func() {
		if globalInterruptHandler.IsForceExit() {
			os.Remove(tmp)
		}
	})
	defer removeCleanup()
	st, _ := f.Stat()
	var size int64
	if st != nil {
		size = st.Size()
	}
	var outSink io.Writer = out
	var outHasher interface {
		io.Writer
		Sum([]byte) []byte
	}
	var outBytes int64
	if isVerifiedMode() {
		h := sha256.New()
		outHasher = h
		outSink = &countingHashWriter{w: out, h: h, n: &outBytes}
	}
	_, err = c.Unpack(outSink, fdsec.WithNameCheck(func(n string) error {
		if !strings.EqualFold(filepath.Ext(n), ".zip") {
			return errNotBackupZip
		}
		return nil
	}), newFdsecTracker("unseal", size), fdsecStreamStop())
	if err == nil && isVerifiedMode() {
		if serr := callstat.Sync("flush.file", out); serr != nil {
			err = serr
		}
	}
	cerr := out.Close()
	if err == nil {
		err = cerr
	}
	if err == nil && isVerifiedMode() {
		var sum [sha256.Size]byte
		copy(sum[:], outHasher.Sum(nil))
		err = verifyWrittenFile(context.Background(), tmp, sum, outBytes)
	}
	if err != nil {
		os.Remove(tmp)
		switch {
		case errors.Is(err, errNotBackupZip):
			return "", exitClassf(10, "%s opened, and what is sealed in it is not a backup zip: restore it with: filedo \"%s\" unsecure", container, container)
		case fdsecStopped(err):
			return "", backupStopped(fdsecEndProgress() + "nothing was restored; the container is untouched")
		}
		backupContainerClass(err)
		return "", fdsecHumanizeError(err)
	}
	fmt.Print(fdsecEndProgress())
	return tmp, nil
}
