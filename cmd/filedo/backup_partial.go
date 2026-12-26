package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedo/fsx"
)

// Post-publish cleanup of the stale `.filedo-partial` files of a `gen` or
// `keep-days` set (CLI-EVENT-STREAM 0.24 items W and X, FILEDO-1014). It runs
// only after a complete archive of the set is verified, published and
// retirement is over, so a `--resume` candidate survives until a fresh complete
// backup exists. Removal is best effort: it never changes the run's verdict.

// The details.reason tokens of the cleanup findings (item X.2).
const (
	reasonPartialCleared    = "partial-cleared"
	reasonPartialNotCleared = "partial-not-cleared"
)

// backupPriorMark marks the staged prior archive of a `--resume` run.
const backupPriorMark = ".prior"

// cutSuffixFold drops suffix from name, matching it as Windows does.
func cutSuffixFold(name, suffix string) (string, bool) {
	n := len(name) - len(suffix)
	if n < 0 || !strings.EqualFold(name[n:], suffix) {
		return name, false
	}
	return name[:n], true
}

// backupStalePartial reports whether name is a leftover of the set this run
// completed (item W.2 and W.3). Exactly one of gen and keep is not nil.
func backupStalePartial(name string, gen *backupGen, keep *backupKeep) bool {
	base, ok := cutSuffixFold(name, fsx.PartialSuffix)
	if !ok {
		return false
	}
	base, _ = cutSuffixFold(base, backupPriorMark)

	var ext string
	if gen != nil {
		ext = gen.ext
	} else {
		ext = keep.ext
	}
	exts := []string{ext}
	if strings.EqualFold(ext, fdsecExtension) {
		exts = append(exts, ".zip") // the sealed run's intermediate zip
	}
	for _, e := range exts {
		if gen != nil {
			if _, ok := backupGenNumber(base, gen.stem, e, backupGenMax); ok || strings.EqualFold(base, gen.stem+"_incomplete"+e) {
				return true
			}
			continue
		}
		if strings.EqualFold(base, keep.stem+"-incomplete"+e) {
			return true
		}
		if stamp, ok := backupKeepTimestamp(base, keep.stem, e); ok {
			// The published run's own stamp, at the minute its name carries.
			run, err := time.ParseInLocation("0601021504", keep.now.Format("0601021504"), time.Local)
			return err == nil && stamp.Before(run)
		}
	}
	return false
}

// backupClearPartials removes the set's stale partials, names each one removed
// or skipped in its own finding, and publishes clearedPartials (item X.1).
func backupClearPartials(gen *backupGen, keep *backupKeep) {
	var dir, live string
	switch {
	case gen != nil:
		dir, live = gen.dir, gen.livePrior
	case keep != nil:
		dir, live = keep.dir, keep.livePrior
	default:
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		fmt.Printf("Note: %s could not be listed, so older unfinished backup files were not looked for: %v\n", dir, err)
		return
	}
	cleared := 0
	for _, e := range entries {
		// Regular files only: never a folder, a link or another reparse point.
		if !e.Type().IsRegular() || !backupStalePartial(e.Name(), gen, keep) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if live != "" && strings.EqualFold(filepath.Base(live), e.Name()) {
			continue
		}
		switch rerr := os.Remove(p); {
		case rerr == nil:
			cleared++
			fmt.Printf("Removed the unfinished file of an earlier backup: %s\n", p)
			EmitFindingEvent("info", "Removed the unfinished file of an earlier backup: "+p, backupFileDetails(reasonPartialCleared, p))
		case errors.Is(rerr, os.ErrNotExist):
			// Gone since the listing: neither cleared nor warned.
		default:
			fmt.Printf("Note: the unfinished file of an earlier backup could not be removed: %s: %v\n", p, rerr)
			EmitFindingEvent("warning", "The unfinished file of an earlier backup could not be removed: "+p, backupFileDetails(reasonPartialNotCleared, p))
		}
	}
	runNumber("clearedPartials", cleared)
}
