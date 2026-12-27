package main

import (
	"archive/zip"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"crypto/sha256"

	"golang.org/x/term"

	"filedo/backupset"
	"filedo/backupzip"
	"filedo/fdsec"
	"filedo/fsx"
)

// `filedo backup set ..` (FILEDO-1113): named multi-location backup sets. The
// model, planner, packer and return-to-place restore live in package backupset;
// this file is the command line, the destination and retention rules of
// `filedo backup`, sealing, and the undo journal of a replacing restore.

// backupSetVerbs are the subcommands. A `set` followed by any other word is
// the folder of that name, as it always was.
var backupSetVerbs = map[string]bool{
	"create": true, "add": true, "remove": true, "exclude": true, "include-secret": true,
	"list": true, "show": true, "delete": true, "plan": true, "run": true, "map": true, "restore": true,
}

// isBackupSetLine reports whether the words after `backup` are a set command.
func isBackupSetLine(args []string) bool {
	return len(args) > 1 && strings.EqualFold(args[0], "set") && backupSetVerbs[strings.ToLower(args[1])]
}

// backupSetOpts is the parsed command line of one set subcommand.
type backupSetOpts struct {
	sub   string
	name  string // the set name, or the archive of map and restore
	paths []string

	add, excludePath, excludeDir, excludeFile, includeSecret []string

	removeRules bool
	b           backupOpts // to, level, gen, keep-days, sec, cred, yes, permanent, skip-links
	remap       backupset.RemapOptions
	only        []string
}

func parseBackupSetArgs(args []string) (*backupSetOpts, error) {
	if len(args) == 0 || !backupSetVerbs[strings.ToLower(args[0])] {
		return nil, exitClassf(10, "backup set takes a subcommand: create, add, remove, exclude, include-secret, list, show, delete, plan, run, map or restore")
	}
	o := &backupSetOpts{sub: strings.ToLower(args[0]), b: backupOpts{level: -1}}
	sub := o.sub
	named := false
	opens := sub == "map" || sub == "restore"
	only := func(flag string, subs ...string) error {
		for _, s := range subs {
			if s == sub {
				return nil
			}
		}
		return exitClassf(10, "unknown option %q for backup set %s", flag, sub)
	}
	for i := 1; i < len(args); i++ {
		t := args[i]
		lt := strings.ToLower(t)
		key, inline, hasEq := strings.Cut(t, "=")
		key = strings.ToLower(key)
		value := func() (string, error) { return consumeFlagValue(args, &i, key, inline, hasEq) }
		list := func(dst *[]string, subs ...string) error {
			if err := only(key, subs...); err != nil {
				return err
			}
			v, err := value()
			if err != nil {
				return err
			}
			*dst = append(*dst, v)
			return nil
		}
		number := func(min, max int) (int, error) {
			if err := only(lt, "run"); err != nil {
				return 0, err
			}
			if i+1 < len(args) {
				if n, err := strconv.Atoi(args[i+1]); err == nil && n >= min && n <= max {
					i++
					return n, nil
				}
			}
			return 0, exitClassf(10, "%s takes a number from %d to %d", lt, min, max)
		}
		var err error
		switch {
		case lt == "nohist" || lt == "no_history":
		case key == "--add":
			err = list(&o.add, "create")
		case key == "--exclude-path":
			err = list(&o.excludePath, "create")
		case key == "--exclude-dir":
			err = list(&o.excludeDir, "create")
		case key == "--exclude-file":
			err = list(&o.excludeFile, "create")
		case key == "--include-secret":
			err = list(&o.includeSecret, "create")
		case key == "--path":
			err = list(&o.excludePath, "exclude")
		case key == "--dir":
			err = list(&o.excludeDir, "exclude")
		case key == "--file":
			err = list(&o.excludeFile, "exclude")
		case lt == "--remove":
			err = only(lt, "exclude", "include-secret")
			o.removeRules = true
		case key == "--only":
			err = list(&o.only, "restore")
		case key == "--remap":
			var v string
			if err = only(key, "map", "restore"); err == nil {
				if v, err = value(); err == nil {
					from, to, ok := strings.Cut(v, "=")
					if !ok || from == "" || to == "" {
						err = exitClassf(10, "--remap takes <from>=<to>")
					}
					o.remap.PrefixMaps = append(o.remap.PrefixMaps, backupset.PrefixMap{From: from, To: to})
				}
			}
		case key == "--remap-drive":
			var v string
			if err = only(key, "map", "restore"); err == nil {
				if v, err = value(); err == nil {
					from, to, ok := strings.Cut(v, "=")
					if !ok || from == "" || to == "" {
						err = exitClassf(10, "--remap-drive takes <X>=<Y>")
					} else {
						if o.remap.DriveMap == nil {
							o.remap.DriveMap = map[string]string{}
						}
						o.remap.DriveMap[from] = to
					}
				}
			}
		case key == "--remap-user":
			err = only(key, "map", "restore")
			o.remap.RemapUser = true
			switch {
			case hasEq:
				o.remap.UserProfile = inline
			case i+1 < len(args) && o.name != "" && backupSetUserValue(args[i+1]):
				o.remap.UserProfile = args[i+1]
				i++
			}
		case isBackupSetConflictFlag(t):
			if err = only("--on-conflict", "restore"); err == nil {
				var p ConflictPolicy
				if p, err = consumeConflictFlag(args, &i); err == nil {
					o.b.conflict, o.b.haveConflict = p, true
				}
			}
		case lt == "to":
			if err = only(lt, "run"); err == nil {
				if i+1 >= len(args) {
					err = exitClassf(10, "to needs a destination")
				} else {
					o.b.to, o.b.haveTo = args[i+1], true
					i++
				}
			}
		case lt == "level":
			o.b.level, err = number(0, 9)
		case lt == "gen":
			o.b.gen, err = number(1, backupGenMax)
		case lt == "keep-days":
			o.b.keepDays, err = number(1, backupGenMax)
		case lt == "stem":
			if err = only(lt, "run"); err == nil {
				if i+1 >= len(args) {
					err = exitClassf(10, "stem needs a name: one file-name part")
				} else if why := backupStemProblem(args[i+1]); why != "" {
					err = exitClassf(10, "the stem is one file-name part, and this one is refused: %s", why)
				} else {
					o.b.stem = args[i+1]
					i++
				}
			}
		case lt == "sec":
			o.b.sec, err = true, only(lt, "run")
		case lt == "keep-zip":
			o.b.keepZip, err = true, only(lt, "run")
		case lt == "keep-monthly":
			o.b.keepMonthly, err = true, only(lt, "run")
		case lt == "skip-links":
			o.b.skipLinks, err = true, only(lt, "plan", "run")
		case lt == "--permanent" || lt == "--no-undo":
			o.b.permanent, err = true, only(lt, "restore")
		case lt == "y" || lt == "-y" || lt == "--yes" || lt == "force" || lt == "--force":
			o.b.yes, err = true, only(lt, "delete", "run", "restore")
		case (sub == "run" || opens) && backupCredentialWord(t, o.name == ""):
			if o.b.cred.given() {
				return nil, exitClassf(10, "one password source only: p:, pf:, pe: or k:")
			}
			a, _ := credentialToken(t)
			o.b.cred = a
		case strings.HasPrefix(t, "--"):
			err = exitClassf(10, "unknown option %q for backup set %s", key, sub)
		case !named && sub != "list":
			o.name, named = t, true
		case sub == "add" || sub == "remove" || sub == "include-secret":
			o.paths = append(o.paths, t)
		default:
			return nil, exitClassf(10, "backup set %s was given a word it does not take (it is not repeated here, in case it is a password - a password is written p:<password>)", sub)
		}
		if err != nil {
			return nil, err
		}
	}
	if sub != "list" && o.name == "" {
		if opens {
			return nil, exitClassf(10, "backup set %s needs an archive: filedo backup set %s <archive.zip|archive.fd-sec>", sub, sub)
		}
		return nil, exitClassf(10, "backup set %s needs the name of the set", sub)
	}
	switch {
	case (sub == "add" || sub == "remove" || sub == "include-secret") && len(o.paths) == 0:
		return nil, exitClassf(10, "backup set %s needs at least one path", sub)
	case sub == "exclude" && len(o.excludePath)+len(o.excludeDir)+len(o.excludeFile) == 0:
		return nil, exitClassf(10, "backup set exclude needs --path, --dir or --file")
	case o.b.keepZip && !o.b.sec:
		return nil, exitClassf(10, "keep-zip keeps the zip a sealed backup was made from; it needs sec")
	case o.b.cred.given() && sub == "run" && !o.b.sec:
		return nil, exitClassf(10, "a password seals the backup, which needs sec")
	case o.b.gen > 0 && o.b.keepDays > 0:
		return nil, exitClassf(10, "gen and keep-days cannot be combined")
	case o.b.keepMonthly && o.b.keepDays == 0:
		return nil, exitClassf(10, "keep-monthly needs keep-days")
	case o.b.stem != "" && o.b.gen == 0 && o.b.keepDays == 0:
		return nil, exitClassf(10, "stem needs gen or keep-days")
	case (o.b.gen > 0 || o.b.keepDays > 0) && o.b.keepZip:
		return nil, exitClassf(10, "keep-zip is not combined with gen or keep-days")
	}
	return o, nil
}

func isBackupSetConflictFlag(t string) bool {
	is, _, _ := isConflictFlagToken(t)
	return is
}

// backupSetUserValue reports whether the word after --remap-user names the
// user; otherwise the flag stands bare and means the current profile.
func backupSetUserValue(t string) bool {
	switch strings.ToLower(t) {
	case "y", "force", "nohist", "no_history":
		return false
	}
	// A profile folder on drive P: or K: is a path, not a password source.
	return !strings.HasPrefix(t, "-") && !backupCredentialWord(t, true)
}

// handleBackupSetCommand is `filedo backup set ..`; args start at the subcommand.
func handleBackupSetCommand(args []string, hl *HistoryLogger) error {
	o, err := parseBackupSetArgs(args)
	sub, target := "", ""
	if o != nil {
		sub, target = " "+o.sub, o.name
	}
	hl.SetCommand("backup set"+sub, target, "backup")
	beginRun(runActs, "backup set", target, append([]string{"backup", "set"}, args...))
	if rerr := refuseUnsupportedResume("backup set", activeResume()); rerr != nil {
		return rerr
	}
	if perr := refusePlanOutUnsupported("backup set"); perr != nil {
		return perr
	}
	if isAtomicMode() {
		return refuseAtomicIrreversible("backup set", "a backup set run or restore is not an atomic transaction")
	}
	restoreModes, rmErr := applyPendingRunModes("backup set")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	if isDryRun() && o.sub != "run" && o.sub != "restore" && o.sub != "plan" {
		return exitClassf(10, "--dry-run works with backup set plan, run and restore")
	}
	store := backupset.NewStore()
	switch o.sub {
	case "list":
		return runBackupSetList(store)
	case "map", "restore":
		if o.sub == "restore" && !o.b.permanent && envNoRecycle() {
			o.b.permanent = true
		}
		return runBackupSetOpen(o, hl)
	case "create":
		return runBackupSetCreate(store, o)
	}
	set, err := store.Load(o.name)
	if errors.Is(err, backupset.ErrNotFound) {
		return exitClassf(11, "there is no backup set named %q; see: filedo backup set list", o.name)
	}
	if err != nil {
		return exitClassf(10, "%v", err)
	}
	switch o.sub {
	case "show":
		backupSetPrint(set)
		return nil
	case "delete":
		if err := confirmUndoableOp("deleting a backup set", fmt.Sprintf("Delete the backup set %q? Its archives and source files stay.", set.Name), o.b.yes); err != nil {
			return err
		}
		if err := store.Delete(set.Name); err != nil {
			return err
		}
		runData("deleted", set.Name)
		fmt.Printf("OK the backup set %q was deleted; no archive or source file was touched.\n", set.Name)
		return nil
	case "plan":
		plan, err := backupSetPlan(set, o.b.skipLinks)
		if err != nil {
			return err
		}
		backupSetReportPlan(plan)
		return nil
	case "run":
		return backupOffendingFile(runBackupSetRun(set, o, hl))
	case "add":
		for _, p := range o.paths {
			if err := backupSetAddItem(set, p); err != nil {
				return err
			}
		}
	case "remove":
		for _, p := range o.paths {
			if err := backupSetRemoveItem(set, p); err != nil {
				return err
			}
		}
	case "exclude":
		backupSetExclude(set, o, o.removeRules)
	case "include-secret":
		set.SecretIncludes = backupSetToggle(set.SecretIncludes, o.paths, o.removeRules)
	}
	return backupSetSave(store, set)
}

func backupSetSave(store *backupset.Store, set *backupset.Set) error {
	set.UpdatedAt = time.Now().UTC()
	norm, err := set.Normalize()
	if err != nil {
		return exitClassf(10, "%v", err)
	}
	if err := store.Save(norm); err != nil {
		return err
	}
	backupSetPrint(norm)
	return nil
}

func runBackupSetCreate(store *backupset.Store, o *backupSetOpts) error {
	set, err := backupset.NewSet(o.name, time.Now())
	if err != nil {
		return exitClassf(10, "%v", err)
	}
	exists, err := store.Exists(o.name)
	if err != nil {
		return err
	}
	if exists {
		return exitClassf(10, "the backup set %q already exists; add to it with: filedo backup set add", o.name)
	}
	for _, p := range o.add {
		if err := backupSetAddItem(set, p); err != nil {
			return err
		}
	}
	backupSetExclude(set, o, false)
	set.SecretIncludes = backupSetToggle(set.SecretIncludes, o.includeSecret, false)
	return backupSetSave(store, set)
}

func backupSetAddItem(set *backupset.Set, p string) error {
	if err := refuseRawDeviceOrAbs(p); err != nil {
		return err
	}
	abs, err := backupset.CleanAbsPath(p)
	if err != nil {
		return exitClassf(10, "%v", err)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return exitClassf(11, "%s cannot be read: %v", abs, err)
	}
	for _, it := range set.Items {
		overlap, err := fsx.Overlap(it.Path, abs)
		if err != nil {
			// The stored item is not reachable now; compare the spelling.
			overlap = strings.EqualFold(it.Path, abs)
		}
		if overlap {
			return exitClassf(10, "%s duplicates or overlaps %s, which the set already holds", abs, it.Path)
		}
	}
	kind := backupset.ItemKindFile
	if fi.IsDir() {
		kind = backupset.ItemKindDir
	}
	set.Items = append(set.Items, backupset.Item{Kind: kind, Path: abs})
	return nil
}

func backupSetRemoveItem(set *backupset.Set, p string) error {
	abs, err := backupset.CleanAbsPath(p)
	if err != nil {
		return exitClassf(10, "%v", err)
	}
	for i, it := range set.Items {
		if strings.EqualFold(it.Path, abs) || (it.Label != "" && strings.EqualFold(it.Label, p)) {
			set.Items = append(set.Items[:i], set.Items[i+1:]...)
			return nil
		}
	}
	return exitClassf(10, "the set holds no item %s", abs)
}

// backupSetToggle adds the words to list, or takes them out, ignoring case.
func backupSetToggle(list, words []string, remove bool) []string {
	for _, w := range words {
		at := -1
		for i, have := range list {
			if strings.EqualFold(have, w) {
				at = i
				break
			}
		}
		switch {
		case remove && at >= 0:
			list = append(list[:at], list[at+1:]...)
		case !remove && at < 0:
			list = append(list, w)
		}
	}
	return list
}

func backupSetExclude(set *backupset.Set, o *backupSetOpts, remove bool) {
	for _, group := range []struct {
		kind     string
		patterns []string
	}{
		{backupset.ExcludeKindPath, o.excludePath},
		{backupset.ExcludeKindDir, o.excludeDir},
		{backupset.ExcludeKindFile, o.excludeFile},
	} {
		for _, p := range group.patterns {
			at := -1
			for i, r := range set.Excludes {
				if r.Kind == group.kind && strings.EqualFold(r.Pattern, p) {
					at = i
					break
				}
			}
			switch {
			case remove && at >= 0:
				set.Excludes = append(set.Excludes[:at], set.Excludes[at+1:]...)
			case !remove && at < 0:
				set.Excludes = append(set.Excludes, backupset.ExcludeRule{Kind: group.kind, Pattern: p})
			}
		}
	}
}

func backupSetPrint(set *backupset.Set) {
	runData("set", set)
	fmt.Printf("Backup set %q: %d item(s)\n", set.Name, len(set.Items))
	for _, it := range set.Items {
		fmt.Printf("  %-4s %s\n", it.Kind, it.Path)
	}
	for _, r := range set.Excludes {
		fmt.Printf("  exclude %-4s %s\n", r.Kind, r.Pattern)
	}
	for _, s := range set.SecretIncludes {
		fmt.Printf("  include secret %s\n", s)
	}
}

func runBackupSetList(store *backupset.Store) error {
	sets, err := store.List()
	if err != nil {
		return err
	}
	if sets == nil {
		sets = []*backupset.Set{}
	}
	runData("sets", sets)
	runNumber("count", len(sets))
	if len(sets) == 0 {
		fmt.Println("No backup sets yet: filedo backup set create <name> --add <path>")
	}
	for _, s := range sets {
		fmt.Printf("%s  (%d item(s))\n", s.Name, len(s.Items))
	}
	return nil
}

func backupSetPlan(set *backupset.Set, skipLinks bool) (*backupset.PlanResult, error) {
	if len(set.Items) == 0 {
		return nil, exitClassf(10, "the backup set %q has no items: filedo backup set add %s <path>", set.Name, set.Name)
	}
	plan, err := backupset.Plan(set, backupset.PlanOptions{
		IsLink: fdsecRefusedReparse, SkipLinks: skipLinks, Stop: guardBudgetStop(),
		Workers: workersForPaths(WorkloadMetadataWalk, set.Items[0].Path),
	})
	var linkErr *backupzip.LinkError
	switch {
	case errors.Is(err, backupzip.ErrStopped):
		return nil, backupStopped("nothing was written; the sources are untouched")
	case errors.As(err, &linkErr):
		return nil, backupSourceRefused("%v", err)
	}
	return plan, err
}

func backupSetReportPlan(plan *backupset.PlanResult) {
	runData("plan", plan)
	runNumber("plannedFiles", plan.Files)
	runNumber("plannedBytes", plan.Bytes)
	runNumber("excluded", plan.Excluded)
	runNumber("secretExcluded", len(plan.SecretExcluded))
	runNumber("skippedLinks", len(plan.SkippedLinks))
	for _, it := range plan.Items {
		fmt.Printf("  %-24s %s file(s), %s  %s\n", it.ID, formatCount(it.Files), formatBytes(uint64(it.Bytes)), it.Path)
	}
	if plan.Excluded > 0 {
		fmt.Printf("Excluded by the set's rules: %d\n", plan.Excluded)
	}
	for _, s := range plan.SecretExcluded {
		fmt.Printf("Warning: left out, it looks like a secret: %s (keep it with: filedo backup set include-secret %s \"%s\")\n", s.Path, plan.Set.Name, s.Path)
	}
	for _, s := range plan.SecretIncluded {
		fmt.Printf("Secret file kept, as asked: %s\n", s.Path)
	}
	for _, l := range plan.SkippedLinks {
		fmt.Printf("Skipped link (skip-links; what it points to is not in the backup): %s\n", l)
	}
	fmt.Printf("Total: %s file(s), %s\n", formatCount(plan.Files), formatBytes(uint64(plan.Bytes)))
}

// runBackupSetRun packs a set under the destination, retention and sealing
// rules of `filedo backup` (runBackup); without `to` the archive goes into the
// current folder, because a set has no one folder to stand beside.
func runBackupSetRun(set *backupset.Set, so *backupSetOpts, hl *HistoryLogger) error {
	o := &so.b
	o.src = set.Name
	if o.haveTo {
		if err := refuseRawDeviceOrAbs(o.to); err != nil {
			return err
		}
	}
	runStep("walk", "Listing the files the backup set carries")
	plan, err := backupSetPlan(set, o.skipLinks)
	if err != nil {
		return err
	}
	backupSetReportPlan(plan)
	name := plan.Set.Name
	outDir, err := os.Getwd()
	if err != nil {
		return err
	}
	zipPath := filepath.Join(outDir, name+"-"+time.Now().Format("0601021504")+".zip")
	var gen *backupGen
	var keep *backupKeep
	var auto *backupDated
	autoDir := ""
	if !o.haveTo {
		autoDir = outDir
	}
	switch {
	case o.gen > 0:
		if gen, err = backupGenPlan(o, name, outDir); err != nil {
			return err
		}
		zipPath = filepath.Join(gen.dir, backupGenName(gen.stem, gen.number, ".zip"))
	case o.keepDays > 0:
		if keep, err = backupKeepPlan(o, name, outDir); err != nil {
			return err
		}
		zipPath = keep.zipPath
	case o.haveTo:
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
			if zipPath, err = backupZipPath(to, o.sec); err != nil {
				return err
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
	if gen == nil && keep == nil {
		var taken []string
		if !o.sec || o.keepZip {
			taken = append(taken, zipPath)
		}
		if o.sec {
			taken = append(taken, containerPath)
		}
		for _, p := range taken {
			if _, err := os.Lstat(p); err == nil {
				return backupDestinationRefused("%s already exists; a backup never replaces a file - name another destination with to", p)
			}
		}
	}
	wholeDrive := false
	var w backupzip.Walked
	for _, it := range plan.Items {
		if it.Kind == backupset.ItemKindDir {
			if inside, err := fsx.Within(filepath.Dir(zipPath), it.Path); err != nil {
				return err
			} else if inside {
				return backupDestinationRefused("the backup would be written inside %s, a folder it packs; name a place outside it with to", it.Path)
			}
			wholeDrive = wholeDrive || backupIsRoot(it.Path)
		}
		w.Entries = append(w.Entries, it.Entries...)
	}
	w.Files, w.Bytes = plan.Files, plan.Bytes
	if gerr := refuseGuardrailPreflight("backup", w.Files, w.Bytes, activeGuardrails()); gerr != nil {
		return gerr
	}
	need := w.Bytes + int64(len(w.Entries))*256 + 4096
	if o.sec {
		need = 2*need + 64<<10
	}
	if free, ferr := fdsecFreeSpaceFor(filepath.Dir(zipPath)); ferr == nil && int64(free) < need {
		return exitClassf(13, "%s has %s free and this backup needs about %s; free some space or name another destination with to", filepath.Dir(zipPath), formatBytes(uint64(free)), formatBytes(uint64(need)))
	}
	if isDryRun() {
		runSetData(map[string]interface{}{"dryRun": true, "destination": final, "sealed": o.sec, "keepZip": o.keepZip})
		fmt.Printf("Dry run (backup set run): would pack %s file(s) (%s) -> %s; nothing written.\n",
			formatCount(w.Files), formatBytes(uint64(w.Bytes)), final)
		return nil
	}
	if wholeDrive {
		if err := confirmUndoableOp("backing up a whole drive or share", fmt.Sprintf("The set holds a whole drive or share; back it up into %s?", final), o.yes); err != nil {
			return err
		}
	}
	level := o.level
	if level < 0 {
		runStep("probe", "Choosing the zip density")
		p, err := backupzip.Probe(w, nil, runStopRequested)
		if errors.Is(err, backupzip.ErrStopped) {
			return backupStopped("nothing was written; the sources are untouched")
		}
		if err != nil {
			return err
		}
		level = p.Level
		fmt.Printf("density: level %d (probe %.1f s, %d files)\n", level, p.Seconds, p.Files)
	}
	var cred fdsec.Credential
	if o.sec {
		if cred, err = resolveCredential(o.cred, true, "Password (no echo; empty = obfuscation only, no secrecy): "); err != nil {
			return err
		}
		if len(cred) == 0 {
			fmt.Println("Note: the password is EMPTY - the sealed backup is obfuscation only, with no secrecy: anyone can open it.")
		}
	}
	if gen != nil || keep != nil {
		partials := []string{fsx.PartialName(zipPath)}
		if o.sec {
			partials = append(partials, fsx.PartialName(containerPath))
		}
		for _, p := range partials {
			if err := backupGenClearPartial(p); err != nil {
				return err
			}
		}
		if o.sec {
			removeFdsecPartials(fsx.PartialName(containerPath))
		}
	}
	runStep("pack", "Packing the zip")
	tracker := NewProgressTracker(w.Files, w.Bytes)
	workers := workersForPaths(WorkloadBackupCPU, plan.Items[0].Path, filepath.Dir(zipPath))
	if isBackgroundMode() {
		workers = 1
	}
	packed, err := backupset.Pack(zipPath, plan, backupset.PackOptions{
		Level: level, Stop: guardBudgetStop(), Workers: workers,
		Keep: o.sec || gen != nil || keep != nil || auto != nil,
		Progress: func(files, bytes int64) {
			tracker.Update(files, bytes)
			tracker.PrintProgress("pack")
		},
		RegisterCleanup: func(cleanup func()) func() {
			return globalInterruptHandler.AddCleanup(func() {
				if globalInterruptHandler.IsForceExit() {
					cleanup()
				}
			})
		},
	})
	if errors.Is(err, backupzip.ErrStopped) {
		return backupStopped("nothing was written; the sources are untouched")
	}
	if err != nil {
		return err
	}
	res := packed.Pack
	fmt.Println()
	backupReportPack(res)
	runNumber("files", res.Files)
	runNumber("bytes", res.Bytes)
	runNumber("level", level)
	source := "set " + name
	switch {
	case o.sec:
		return backupSeal(res, zipPath, containerPath, cred, o, gen, keep, auto, hl)
	case gen != nil:
		return backupGenFinishPlain(res, source, level, gen, hl)
	case keep != nil:
		return backupKeepFinishPlain(res, source, level, keep, hl)
	case auto != nil:
		if runStopRequested() {
			os.Remove(res.Path)
			return backupStopped("nothing was written; the sources are untouched")
		}
		if err := auto.publish(backupDatedMove{res.Path, ".zip"}); err != nil {
			return err
		}
		res.Path = auto.path(auto.seq, ".zip")
	}
	runNumber("archiveBytes", res.Size)
	runArtifact("archive", res.Path)
	runData("format", "zip")
	fmt.Printf("OK %s -> %s (level %d, %s files, %s -> %s)\n", source, res.Path, level, formatCount(res.Files), formatBytes(uint64(res.Bytes)), formatBytes(uint64(res.Size)))
	hl.SetResult("archive", res.Path)
	return nil
}

// backupSetArchiveError puts a set archive's refusal into its exit class.
func backupSetArchiveError(path string, err error) error {
	switch {
	case errors.Is(err, backupset.ErrNoManifest):
		return exitClassf(10, "%s is not a backup set archive: unpack it with: filedo restore \"%s\"", path, path)
	case errors.Is(err, backupzip.ErrStopped):
		return backupStopped("the archive is untouched")
	case errors.Is(err, backupset.ErrUnknownItem):
		return exitClassf(10, "%s: %v", path, err)
	case errors.Is(err, zip.ErrFormat):
		return defectf("%s is not a zip archive that can be read (%v)", path, err)
	case errors.Is(err, backupset.ErrBadManifest), errors.Is(err, backupzip.ErrHostileEntry), errors.Is(err, backupzip.ErrChecksum):
		return defectf("%s: %v", path, err)
	}
	return err
}

// runBackupSetOpen is map and restore: a sealed archive is opened into the
// user-only reveal sandbox, which is removed however the run ends.
func runBackupSetOpen(o *backupSetOpts, hl *HistoryLogger) error {
	if err := refuseRawDeviceOrAbs(o.name); err != nil {
		return err
	}
	path, err := fsx.Abs(o.name)
	if err != nil {
		return err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("the archive %s cannot be read: %w", path, err)
	}
	if fi.IsDir() {
		return exitClassf(10, "%s is a folder: backup set %s takes a .zip or .fd-sec archive", path, o.sub)
	}
	sealed := strings.EqualFold(filepath.Ext(path), fdsecExtension)
	if !sealed && o.b.cred.given() {
		return exitClassf(10, "%s is a plain zip and needs no password; drop the password", path)
	}
	zipPath := path
	if sealed {
		tmp, sb, err := backupVerifyUnseal(path, fi, &o.b)
		if err != nil {
			return err
		}
		defer sb.close()
		zipPath = tmp
	}
	if o.sub == "restore" {
		return runBackupSetRestore(o, path, zipPath, hl)
	}
	m, err := backupset.ReadManifest(zipPath)
	if err != nil {
		return backupSetArchiveError(path, err)
	}
	targets, err := backupset.ResolveTargets(m, o.remap)
	if err != nil {
		return backupSetArchiveError(path, exitClassf(10, "%v", err))
	}
	runData("manifest", m)
	runData("targets", targets)
	fmt.Printf("Backup set %q, made %s on %s\n", m.SetName, m.CreatedAt.Local().Format("2006-01-02 15:04"), m.SourceHost)
	for _, t := range targets {
		fmt.Printf("  %-24s %s file(s)  %s -> %s\n", t.ID, formatCount(t.Files), t.OriginalPath, t.TargetPath)
	}
	return nil
}

// backupSetConflict refuses a restore over differing files: exit 10, reason "conflict".
func backupSetConflict(err error) error {
	return &jsonRefusalError{code: 10, reason: reasonConflict, err: err}
}

func backupSetReportConflicts(conflicts []backupset.RestoreEntry, policy string) {
	runData("conflicts", conflicts)
	runNumber("conflictFiles", len(conflicts))
	for _, c := range conflicts {
		runConflictItem("file", c.TargetPath, "", policy, c.Reason)
		fmt.Printf("  differs: %s (%s)\n", c.TargetPath, c.Reason)
	}
}

func runBackupSetRestore(o *backupSetOpts, archive, zipPath string, hl *HistoryLogger) error {
	opts := backupset.RestoreOptions{
		Remap:     o.remap,
		Policy:    backupset.ConflictPolicy(o.b.conflict),
		OnlyItems: o.only,
		Stop:      runStopRequested,
	}
	runStep("inspect", "Comparing the archive with the disk")
	insp, err := backupset.InspectRestore(zipPath, opts)
	if err != nil {
		return backupSetArchiveError(archive, err)
	}
	runData("targets", insp.Targets)
	for _, t := range insp.Targets {
		fmt.Printf("  %-24s -> %s\n", t.ID, t.TargetPath)
	}
	// Another computer may lack a drive of the old one; say so before anything is written.
	for _, t := range insp.Targets {
		vol := filepath.VolumeName(t.TargetPath)
		if _, serr := os.Stat(vol + `\`); errors.Is(serr, os.ErrNotExist) {
			return exitClassf(11, "%s of item %s is not on this computer; nothing was written - send it elsewhere with --remap-drive or --remap, or restore the other items with --only", vol, t.ID)
		}
	}
	fmt.Printf("restore: %d to create (%s), %d identical, %d differing\n",
		insp.CreateCount, formatBytes(uint64(insp.CreateBytes)), insp.IdenticalCount, insp.ConflictCount)
	if isDryRun() {
		runData("dryRun", true)
		runNumber("plannedFiles", insp.CreateCount)
		runNumber("plannedBytes", insp.CreateBytes)
		runNumber("identicalFiles", insp.IdenticalCount)
		backupSetReportConflicts(insp.Conflicts, string(opts.Policy))
		return nil
	}

	// Never overwrite without a decision: a named policy, or an answer at the console.
	if len(insp.Conflicts) > 0 && opts.Policy == backupset.ConflictPolicyUnset {
		backupSetReportConflicts(insp.Conflicts, "")
		refusal := fmt.Sprintf("%d existing file(s) differ; nothing was written - name a decision with --on-conflict keep|replace|newer|rename", len(insp.Conflicts))
		if jsonOutputMode || !term.IsTerminal(int(os.Stdin.Fd())) {
			return backupSetConflict(fmt.Errorf("conflict: %s", refusal))
		}
		fmt.Printf("Replace these %d file(s)? (y = replace, k = keep them, anything else = stop): ", len(insp.Conflicts))
		line, rerr := readConsoleLine()
		if rerr != nil {
			return backupSetConflict(fmt.Errorf("conflict: %s", refusal))
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes":
			opts.Policy = backupset.ConflictPolicyReplace
		case "k", "keep":
			opts.Policy = backupset.ConflictPolicyKeep
		default:
			return backupSetConflict(fmt.Errorf("conflict: %s", refusal))
		}
	}
	if len(insp.Conflicts) > 0 && opts.Policy == backupset.ConflictPolicyFail {
		backupSetReportConflicts(insp.Conflicts, string(opts.Policy))
		return backupSetConflict(fmt.Errorf("conflict: %d existing file(s) differ; nothing was written (--on-conflict fail)", len(insp.Conflicts)))
	}

	needByVol := map[string]int64{}
	for _, e := range insp.Entries {
		if e.Action != backupset.ActionIdentical {
			needByVol[filepath.VolumeName(e.TargetPath)] += e.Size
		}
	}
	var planned int64
	for vol, need := range needByVol {
		planned += need
		if free, ferr := fdsecFreeSpaceFor(vol + `\`); ferr == nil && int64(free) < need {
			return exitClassf(13, "%s has %s free and the restore needs %s", vol, formatBytes(uint64(free)), formatBytes(uint64(need)))
		}
	}
	if gerr := refuseGuardrailPreflight("restore", insp.CreateCount+insp.ConflictCount, planned, activeGuardrails()); gerr != nil {
		return gerr
	}

	// A folder with content is never deleted for good to make room for a file.
	if opts.Policy == backupset.ConflictPolicyReplace && o.b.permanent {
		for _, c := range insp.Conflicts {
			if fi, err := os.Lstat(fsx.LongPath(fsx.Exact(c.TargetPath))); err == nil && fi.IsDir() && !c.Dir && !dirIsEmpty(c.TargetPath) {
				return backupSetConflict(fmt.Errorf("conflict: %s is a folder with files where the archive has a file; nothing was written - without --permanent the folder goes to the Recycle Bin", c.TargetPath))
			}
		}
	}

	undo := &backupSetUndo{archive: archive}
	replacing := opts.Policy == backupset.ConflictPolicyReplace || opts.Policy == backupset.ConflictPolicyNewer
	if replacing && !o.b.permanent && len(insp.Conflicts) > 0 {
		byVol := map[string]int64{}
		for _, c := range insp.Conflicts {
			vol, _ := volumeRootForUndoPath(c.TargetPath)
			if fi, err := os.Lstat(c.TargetPath); err == nil {
				byVol[vol] += fi.Size()
			}
		}
		ok, reason, perr := checkRecyclePreflight(byVol)
		if perr != nil {
			return perr
		}
		if !ok {
			return undoPreflightRefusal(reason, "pass --permanent to replace the files permanently without undo")
		}
		undo.files, undo.bytes = int64(len(insp.Conflicts)), planned
		opts.Displace = undo.displace
	}

	runStep("unpack", "Restoring the files")
	res, err := backupset.Restore(zipPath, opts)
	if res != nil {
		undo.finish(res, err)
	} else {
		undo.close("failed", 0, 0)
	}
	if res != nil && errors.Is(err, backupset.ErrConflictsFound) {
		backupSetReportConflicts(res.Conflicts, string(opts.Policy))
		return backupSetConflict(fmt.Errorf("conflict: %w", err))
	}
	if err != nil {
		return backupSetArchiveError(archive, err)
	}
	runNumber("files", res.Files)
	runNumber("bytes", res.Bytes)
	runNumber("createdFiles", len(res.Created))
	runNumber("replacedFiles", len(res.Replaced))
	runNumber("renamedFiles", len(res.Renamed))
	runNumber("identicalFiles", len(res.Identical))
	runNumber("keptFiles", len(res.Kept))
	runData("sourceArchive", archive)
	if opts.Policy != backupset.ConflictPolicyUnset {
		runData("conflictPolicy", string(opts.Policy))
	}
	fmt.Printf("OK restored %s file(s), %s: %d created, %d replaced, %d renamed, %d identical, %d kept\n",
		formatCount(res.Files), formatBytes(uint64(res.Bytes)), len(res.Created), len(res.Replaced), len(res.Renamed), len(res.Identical), len(res.Kept))
	hl.SetResult("files", res.Files)
	return nil
}

// backupSetUndo records what a replacing restore moved to the Recycle Bin, so
// `filedo undo` can put it back. The run is opened with the first replaced
// file, so a restore that replaces nothing leaves no empty run.
type backupSetUndo struct {
	archive   string
	journal   *undoJournalWriter
	files     int64 // planned
	bytes     int64 // planned
	seq       int
	recycled  int64 // files and folders in the Recycle Bin
	displaced int64
	pending   map[string]undoJournalLine // lower-cased path -> recycled line
}

func (u *backupSetUndo) open() error {
	j, err := openUndoJournal(undoRunHeader{
		Operation:    "restore",
		Summary:      "backup set restore " + u.archive,
		Undoable:     true,
		Storage:      "recycle-bin",
		PlannedFiles: u.files,
		PlannedBytes: u.bytes,
	})
	u.journal, u.pending = j, map[string]undoJournalLine{}
	return err
}

// displace moves one existing destination to the Recycle Bin.
func (u *backupSetUndo) displace(path string, isDir bool) error {
	fi, err := os.Lstat(fsx.LongPath(fsx.Exact(path)))
	if err != nil {
		return err
	}
	vol, err := volumeRootForUndoPath(path)
	if err != nil {
		return err
	}
	if u.journal == nil {
		if err := u.open(); err != nil {
			return fmt.Errorf("cannot open undo journal: %w", err)
		}
	}
	u.seq++
	line := undoJournalLine{
		Seq: u.seq, Op: undoOpReplace, Phase: undoPhaseIntent, Src: u.archive, Dst: path,
		IsDir: isDir, Size: fi.Size(), Mtime: formatUndoTime(fi.ModTime()), Mode: uint32(fi.Mode()),
		FileCount: 1, VolumeRoot: vol,
	}
	if isDir {
		line.Op, line.Src, line.Dst = undoOpDeleteDir, path, ""
	}
	if err := u.journal.recordEntry(line); err != nil {
		return err
	}
	rec, err := recycleWithLockRetry(nil, path)
	if err != nil {
		line.Phase = undoPhaseAborted
		_ = u.journal.recordEntry(line)
		return err
	}
	u.recycled++
	line.Phase, line.RecycleInfo, line.RecycleData = undoPhaseRecycled, rec.InfoPath, rec.DataPath
	if isDir {
		line.Phase = undoPhaseDone
	} else {
		u.displaced += fi.Size()
	}
	u.pending[strings.ToLower(path)] = line
	return u.journal.recordEntry(line)
}

// finish records what stands at each replaced path now, then closes the run.
// Where a file took the place of a folder, or a folder the place of a file, the
// newcomer gets rows of its own: undo removes it first, or the old one would
// find its place taken (FILEDO-1381).
func (u *backupSetUndo) finish(res *backupset.RestoreResult, runErr error) {
	if u.journal == nil {
		return
	}
	for _, a := range res.Replaced {
		line, ok := u.pending[strings.ToLower(a.WrittenPath)]
		if !ok {
			continue
		}
		delete(u.pending, strings.ToLower(a.WrittenPath))
		if line.IsDir {
			u.created(a.WrittenPath)
			continue
		}
		st, err := os.Lstat(fsx.LongPath(fsx.Exact(a.WrittenPath)))
		if err != nil {
			continue
		}
		sum, err := backupSetSum(a.WrittenPath)
		if err != nil {
			continue
		}
		line.Phase, line.NewSize, line.NewMtime, line.NewSha256 = undoPhaseDone, st.Size(), formatUndoTime(st.ModTime()), sum
		_ = u.journal.recordEntry(line)
	}
	for _, line := range u.pending {
		if line.IsDir {
			continue // the file that should replace it was not written
		}
		root := fsx.LongPath(fsx.Exact(line.Dst))
		_ = filepath.WalkDir(root, func(p string, e os.DirEntry, err error) error {
			p = line.Dst + strings.TrimPrefix(p, root)
			if err == nil && e.IsDir() {
				u.seq++
				_ = u.journal.recordEntry(undoJournalLine{Seq: u.seq, Op: undoOpCreateDir, Phase: undoPhaseDone, Dst: p, IsDir: true})
			} else if err == nil {
				u.created(p)
			}
			return nil
		})
	}
	status := "completed"
	if runErr != nil {
		status = "partial"
	}
	u.close(status, int64(len(res.Replaced)), res.Bytes)
}

// created records a file that stands where something else stood before.
func (u *backupSetUndo) created(path string) {
	st, err := os.Lstat(fsx.LongPath(fsx.Exact(path)))
	if err != nil {
		return
	}
	sum, err := backupSetSum(path)
	if err != nil {
		return
	}
	u.seq++
	_ = u.journal.recordEntry(undoJournalLine{
		Seq: u.seq, Op: undoOpCreate, Phase: undoPhaseDone, Src: u.archive, Dst: path,
		FileCount: 1, NewSize: st.Size(), NewMtime: formatUndoTime(st.ModTime()), NewSha256: sum,
	})
}

func (u *backupSetUndo) close(status string, files, bytes int64) {
	if u.journal == nil {
		return
	}
	run := u.journal.runID
	_ = u.journal.closeFinish(status, files, bytes, u.displaced)
	u.journal = nil
	if u.recycled > 0 {
		runUndo(true, "recycle-bin", run)
		fmt.Printf("run %d: %d replaced item(s) can be undone with: filedo undo %d\n", run, u.recycled, run)
	}
}

func backupSetSum(path string) (string, error) {
	f, err := os.Open(fsx.LongPath(fsx.Exact(path)))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
