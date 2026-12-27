package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"filedo/backupzip"
)

// A backup of a working folder that met files held open or rewritten while it
// ran (CLI-EVENT-STREAM 0.21 items P and Q, FILEDO-0528). The pack leaves such
// a file out after one retry and lists it; the archive of everything else is
// verified and published, and the run ends Not proven, exit 2, with the token
// backup-incomplete - never Done. In a numbered or dated set the incomplete
// archive takes a name outside the set, so it never takes a number, never
// counts as kept and never retires a complete one; a later complete run clears
// it.

// backupRetryDelay is the pause before a busy or changing file is tried the
// second time; tests shorten it.
var backupRetryDelay = time.Second

// backupIncompletePath is the name an incomplete archive of a set takes:
// `<stem>_incomplete<ext>` beside a numbered set, `<stem>-incomplete<ext>`
// beside a dated one; "" without a set (the archive keeps the name the run chose).
func backupIncompletePath(gen *backupGen, keep *backupKeep) string {
	switch {
	case gen != nil:
		return filepath.Join(gen.dir, gen.stem+"_incomplete"+gen.ext)
	case keep != nil:
		return filepath.Join(keep.dir, keep.stem+"-incomplete"+keep.ext)
	}
	return ""
}

// backupCommitIncomplete moves a verified incomplete archive of a set from its
// partial name to the set's incomplete name. The only file it replaces is an
// earlier incomplete archive of the set (a regular file under that exact name);
// a stop honoured here publishes nothing.
func backupCommitIncomplete(partial, final string, unregister func()) error {
	if runStopRequested() {
		os.Remove(partial)
		return backupStopped("nothing was published; the set is as it was")
	}
	unregister()
	fi, err := os.Lstat(final)
	switch {
	case err == nil && !fi.Mode().IsRegular():
		os.Remove(partial)
		return backupDestinationRefused("%s exists and is not a file; an incomplete backup replaces only an earlier incomplete backup", final)
	case err == nil:
		// os.Rename replaces the earlier incomplete archive in one step.
		if rerr := os.Rename(partial, final); rerr != nil {
			os.Remove(partial)
			return rerr
		}
		return nil
	case !errors.Is(err, os.ErrNotExist):
		os.Remove(partial)
		return err
	}
	if rerr := renameNoReplaceWithLockRetry(nil, partial, final); rerr != nil {
		os.Remove(partial)
		return rerr
	}
	return nil
}

// backupDropIncomplete clears the set's incomplete archive once a complete run
// has published and retired: the complete one is newer by construction.
func backupDropIncomplete(gen *backupGen, keep *backupKeep) {
	p := backupIncompletePath(gen, keep)
	if p == "" {
		return
	}
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	if rerr := os.Remove(p); rerr != nil {
		fmt.Printf("Note: the earlier incomplete backup %s could not be removed: %v\n", p, rerr)
		return
	}
	fmt.Printf("The earlier incomplete backup %s was removed: this complete backup replaces it.\n", p)
}

// backupReportPack says what the pack dropped and left out, and records the
// published count (rule 16 leftOutFiles); each left-out file is named in its
// own warning finding (item P).
func backupReportPack(res backupzip.PackResult) {
	for _, g := range res.Gone {
		fmt.Printf("Gone (removed while the backup ran, not in it): %s\n", g)
	}
	for _, l := range res.LeftOut {
		if l.Reason == backupzip.LeftOutName {
			// Never tried: a file or an empty folder, left out for its name (item AB).
			fmt.Printf("Left out (%s): %s\n", l.Reason, l.Path)
			EmitFindingEvent("warning", "Left out of the backup ("+l.Reason+"): "+l.Path, backupFileDetails(leftOutToken(l.Reason), l.Path))
			runItem("left-out", l.Path, l.Reason)
			continue
		}
		fmt.Printf("Left out (%s, tried twice): %s\n", l.Reason, l.Path)
		EmitFindingEvent("warning", "Left out of the backup ("+l.Reason+"): "+l.Path, backupFileDetails(leftOutToken(l.Reason), l.Path))
		runItem("left-out", l.Path, l.Reason)
	}
	if n := len(res.LeftOut); n > 0 {
		fmt.Printf("%d file(s) left out: this backup is incomplete.\n", n)
	}
	runNumber("leftOutFiles", len(res.LeftOut))
}

// backupIncompleteErr ends a run that published an archive without the files
// it left out: Not proven, exit 2, token backup-incomplete with leftOutFiles.
// nil when nothing was left out.
func backupIncompleteErr(res backupzip.PackResult, archive string) error {
	n := len(res.LeftOut)
	if n == 0 {
		return nil
	}
	names := 0
	for _, l := range res.LeftOut {
		if l.Reason == backupzip.LeftOutName {
			names++
		}
	}
	if names > 0 {
		return withReason(exitClassf(2, "the backup %s was published without %d file(s) or folder(s), %d of them because a name ends in a dot or a space and could not be restored; it is incomplete - rename or exclude those, and run it when nothing writes to the others", archive, n, names),
			reasonBackupIncomplete, map[string]interface{}{"leftOutFiles": n})
	}
	return withReason(exitClassf(2, "the backup %s was published without %d file(s) that stayed in use or kept changing; it is incomplete - exclude them, or run the backup when nothing writes to them", archive, n),
		reasonBackupIncomplete, map[string]interface{}{"leftOutFiles": n})
}

// backupOKWord opens the answer line: OK for a complete archive, INCOMPLETE
// for one published without left-out files.
func backupOKWord(res backupzip.PackResult) string {
	if len(res.LeftOut) > 0 {
		return "INCOMPLETE"
	}
	return "OK"
}

// backupFinishIncompletePlain publishes a plain incomplete archive of a set:
// read back in full under its partial name, then moved to the set's incomplete
// name. Nothing of the set is retired and no set key is published (item Q4).
func backupFinishIncompletePlain(res backupzip.PackResult, abs string, level int, gen *backupGen, keep *backupKeep, hl *HistoryLogger) error {
	return backupFinishIncompletePlainWithHash(res, abs, level, gen, keep, false, producedHash{}, hl)
}

func backupFinishIncompletePlainWithHash(res backupzip.PackResult, abs string, level int, gen *backupGen, keep *backupKeep, wantHash bool, cached producedHash, hl *HistoryLogger) error {
	partial := res.Path
	final := backupIncompletePath(gen, keep)
	removeCleanup := globalInterruptHandler.AddCleanup(func() {
		if globalInterruptHandler.IsForceExit() {
			os.Remove(partial)
		}
	})
	defer removeCleanup()

	runStep("verify", "Reading the incomplete backup back before it is published")
	if err := backupzip.VerifyParallel(partial, res.Files, res.Bytes, workersForPaths(WorkloadBackupCPU, partial), runStopRequested); err != nil {
		os.Remove(partial)
		switch {
		case errors.Is(err, backupzip.ErrStopped):
			return backupStopped("nothing was published; the set is as it was")
		case errors.Is(err, backupzip.ErrVerify):
			return defectf("the incomplete backup does not read back as it was written (%v); nothing was left under a final name", err)
		}
		return err
	}
	if err := backupCommitIncomplete(partial, final, removeCleanup); err != nil {
		return err
	}
	runNumber("archiveBytes", res.Size)
	runArtifact("archive", final)
	if wantHash {
		if herr := recordProducedArchiveHash(final, cached, false); herr != nil {
			EmitFindingEvent("warning", herr.Error(), map[string]interface{}{"path": final})
		}
	}
	recordReceiptFileFromDisk("archived", abs, final, true)
	fmt.Printf("INCOMPLETE %s -> %s (outside the set, nothing retired; level %d, %s files, %s -> %s)\n", abs, final, level, formatCount(res.Files), formatBytes(uint64(res.Bytes)), formatBytes(uint64(res.Size)))
	hl.SetResult("archive", final)
	return backupIncompleteErr(res, final)
}
