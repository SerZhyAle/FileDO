package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedo/backupzip"
	"filedo/fdsec"
	"filedo/fsx"
)

// On-demand verification of a saved backup archive (FILEDO-0292):
//
//	filedo backup verify <archive.zip|archive.fd-sec> [p:<pw>|pf:<file>|pe:<VAR>|k:<keyfile>] [nohist]
//
// Strictly read-only on the archive: never unpacks files to a destination and
// never writes metadata or sidecar files beside the archive. A plain .zip is
// read directly; a sealed .fd-sec is authenticated and unsealed into FileDO's
// user-only sandbox under %LOCALAPPDATA%\FileDO\reveal, checked as a zip, and
// removed on completion, failure, stop, or forced exit (FDSEC-BEHAVIOUR 1.11
// section 21).
//
// Verdict vocabulary (CLI-EVENT-STREAM rule 11):
//   - Passed (exit 0): central directory, restore-path screening, and every
//     file's checksum passed.
//   - Failed (exit 1 for damaged zip; exit 3 or 4 for sealed container
//     credential/tamper/damage): the archive is truncated, corrupted, or holds
//     an unsafe restore path.
//   - Not proven (exit 2/10/11/12/13/14/15, or 6 for unsupported container):
//     could not verify (disconnected drive, network drop, permission denied,
//     locked file, folder or non-archive file).
//   - Stopped (exit 16): cancelled mid-check; archive untouched, no leftovers.

// parseBackupVerifyArgs reads the words after `backup verify`.
func parseBackupVerifyArgs(args []string) (*backupOpts, error) {
	o := &backupOpts{level: -1}
	for i := 0; i < len(args); i++ {
		t := args[i]
		lt := strings.ToLower(t)
		switch {
		case lt == "nohist" || lt == "no_history":
		case lt == "to" || lt == "level" || lt == "gen" || lt == "keep-days" || lt == "stem" || backupOptionWords[lt]:
			return nil, exitClassf(10, "backup verify only checks an existing archive and takes no %s option: filedo backup verify <backup.zip|backup.fd-sec>", lt)
		case backupCredentialWord(t, o.src == ""):
			if o.cred.given() {
				return nil, exitClassf(10, "one password source only: p:, pf:, pe: or k:")
			}
			a, _ := credentialToken(t)
			o.cred = a
		case o.src == "":
			o.src = t
		default:
			return nil, exitClassf(10, "backup verify takes one archive and an optional password source (p:, pf:, pe: or k:); a second word that is not an option was given (it is not repeated here, in case it is a password - a password is written p:<password>)")
		}
	}
	if o.src == "" {
		return nil, exitClassf(10, "backup verify needs an archive: filedo backup verify <backup.zip|backup.fd-sec> (to back up a folder named verify, write .\\verify)")
	}
	return o, nil
}

// handleBackupVerifyCommand is `filedo backup verify ..`.
func handleBackupVerifyCommand(args []string, hl *HistoryLogger) error {
	o, err := parseBackupVerifyArgs(args)
	target := ""
	if o != nil {
		target = o.src
	}
	hl.SetCommand("backup verify", target, "backup-verify")
	beginRun(runJudges, "backup-verify", target, append([]string{"backup", "verify"}, args...))
	if aerr := refuseAtomicOnReadOnly("backup verify", "verifying an existing archive is read-only"); aerr != nil {
		return aerr
	}
	if isDryRun() {
		return refuseDryRunOnReadOnly("backup verify", "verifying an existing archive is read-only")
	}
	if perr := refusePlanOutUnsupported("backup verify"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("backup verify")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	return runBackupVerify(o, hl)
}

// backupVerifyReadError turns an OS or network read failure into a plain
// "could not verify" error with a suggested next step while keeping the
// underlying error wrapped so outcome.go keeps its exact exit class and
// closed reason token (e.g. file-in-use). Never wraps errDefect.
func backupVerifyReadError(path string, err error) error {
	switch {
	case isFileInUseError(err):
		return fmt.Errorf("could not verify %s because another program holds the file open; close that program and run the check again: %w", path, err)
	case failureExitCode(err) == 15:
		return fmt.Errorf("could not verify %s because the network share stopped answering; check the connection and run the check again: %w", path, err)
	case failureExitCode(err) == 12:
		return fmt.Errorf("could not verify %s because access was denied; check the file permissions and run the check again: %w", path, err)
	case failureExitCode(err) == 11:
		return fmt.Errorf("could not verify %s because the archive or drive is not reachable; reconnect the drive or check the path and run the check again: %w", path, err)
	case failureExitCode(err) == 14:
		return fmt.Errorf("could not verify %s because the drive stopped answering while reading; reconnect the drive and run the check again: %w", path, err)
	default:
		return fmt.Errorf("could not verify %s because reading failed; check that the drive is connected and readable and try again: %w", path, err)
	}
}

func runBackupVerify(o *backupOpts, hl *HistoryLogger) error {
	if strings.ContainsAny(filepath.Base(o.src), "*?") {
		return exitClassf(10, "backup verify takes one archive, never a mask")
	}
	if err := refuseOptionAsPath("backup verify", o.src); err != nil {
		return err
	}
	path, err := fsx.Abs(o.src)
	if err != nil {
		return err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return backupVerifyReadError(path, err)
	}
	if fi.IsDir() {
		return exitClassf(10, "%s is a folder: backup verify checks a saved backup archive (.zip or .fd-sec), not a folder - select a backup file to verify", path)
	}
	ext := filepath.Ext(path)
	isZip := backupzip.IsZipExtension(ext) // .zip, or a zip written under another name (FILEDO-0360)
	sealed := strings.EqualFold(ext, fdsecExtension)
	if !isZip && !sealed {
		return exitClassf(10, "%s is not a backup archive (.zip or .fd-sec); the file was not touched - select a saved backup archive to verify", path)
	}
	if !sealed && o.cred.given() {
		return exitClassf(10, "%s is a plain zip and needs no password; drop the password", path)
	}
	if runStopRequested() {
		return backupStopped("verification stopped; the archive is untouched")
	}

	started := time.Now()
	zipPath := path
	if sealed {
		var sb *fdsecStartSandbox
		var uerr error
		zipPath, sb, uerr = backupVerifyUnseal(path, fi, o)
		if uerr != nil {
			return uerr
		}
		defer sb.close()
	}

	runStep("verify", "Verifying the backup archive")
	var tracker *ProgressTracker
	res, err := backupzip.VerifyArchive(zipPath, backupzip.VerifyArchiveOptions{
		Stop:    runStopRequested,
		Workers: workersForPaths(WorkloadBackupCPU, zipPath),
		OnPlan: func(files int64, bytes uint64) {
			tracker = NewProgressTracker(files, int64(bytes))
		},
		Progress: func(files, bytes int64) {
			if tracker != nil {
				tracker.Update(files, bytes)
				tracker.PrintProgress("verify")
			}
		},
	})
	if err != nil {
		if tracker != nil {
			fmt.Println()
		}
		switch {
		case errors.Is(err, backupzip.ErrStopped):
			return backupStopped("verification stopped; the archive is untouched")
		case errors.Is(err, backupzip.ErrVerify), errors.Is(err, backupzip.ErrChecksum), errors.Is(err, backupzip.ErrHostileEntry):
			return defectf("%s is damaged: %v", path, err)
		default:
			return backupVerifyReadError(path, err)
		}
	}
	if tracker != nil {
		fmt.Println()
	}
	runNumber("files", res.Files)
	runNumber("bytes", res.Bytes)
	runNumber("archiveBytes", fi.Size())
	kind := "zip"
	if sealed {
		kind = "sealed backup"
	}
	fmt.Printf("OK %s verified in %s (%s, %s files, %s, archive %s)\n", path, formatDuration(time.Since(started)), kind, formatCount(res.Files), formatBytes(uint64(res.Bytes)), formatBytes(uint64(fi.Size())))
	hl.SetResult("verified", true)
	hl.SetResult("files", res.Files)
	hl.SetResult("bytes", res.Bytes)
	return nil
}

// backupVerifyUnseal opens a sealed backup into FileDO's user+SYSTEM ACL
// sandbox (never beside the archive) and verifies the container end to end.
// The caller closes the returned sandbox to delete the temporary zip.
func backupVerifyUnseal(container string, fi os.FileInfo, o *backupOpts) (string, *fdsecStartSandbox, error) {
	if err := fdsecScreenContainer(container, "backup verify"); err != nil {
		if errors.Is(err, fdsec.ErrCredentialOrTamper) || errors.Is(err, fdsec.ErrDamaged) || errors.Is(err, fdsec.ErrUnsupported) {
			backupContainerClass(err)
			return "", nil, err
		}
		return "", nil, backupVerifyReadError(container, err)
	}
	root, err := fdsecStartRoot(fi.Size())
	if err != nil {
		if reasonDetails(err) != nil {
			return "", nil, &exitClassError{code: 13, err: err}
		}
		return "", nil, err
	}
	cred, err := resolveCredential(o.cred, false, "Password (no echo): ")
	if err != nil {
		return "", nil, err
	}
	f, err := os.Open(container)
	if err != nil {
		return "", nil, backupVerifyReadError(container, err)
	}
	defer f.Close()
	runStep("unseal", "Opening the sealed backup")
	c, err := fdsec.Open(f, cred)
	if err != nil {
		if errors.Is(err, fdsec.ErrCredentialOrTamper) || errors.Is(err, fdsec.ErrDamaged) || errors.Is(err, fdsec.ErrUnsupported) {
			backupContainerClass(err)
			return "", nil, fdsecHumanizeError(err)
		}
		return "", nil, backupVerifyReadError(container, err)
	}
	if c.IsTree() {
		return "", nil, exitClassf(10, "%s holds a folder sealed by secure, not a backup archive: verify it with: filedo fdsec verify \"%s\"", container, container)
	}
	sb, err := fdsecStartSandboxOpen(root)
	if err != nil {
		return "", nil, err
	}
	tmp := filepath.Join(sb.dir, "verify.zip"+fsx.PartialSuffix)
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		sb.close()
		return "", nil, err
	}
	sb.copyPath = tmp
	_, err = c.Unpack(out, fdsec.WithNameCheck(func(n string) error {
		if !strings.EqualFold(filepath.Ext(n), ".zip") {
			return errNotBackupZip
		}
		return nil
	}), newFdsecTracker("unseal", fi.Size()), fdsecStreamStop())
	cerr := out.Close()
	if err == nil {
		err = cerr
	}
	if err != nil {
		sb.close()
		switch {
		case errors.Is(err, errNotBackupZip):
			return "", nil, exitClassf(10, "%s opened, and what is sealed in it is not a backup zip: verify the container with: filedo fdsec verify \"%s\"", container, container)
		case fdsecStopped(err):
			return "", nil, backupStopped(fdsecEndProgress() + "verification stopped; the archive is untouched")
		case errors.Is(err, fdsec.ErrCredentialOrTamper), errors.Is(err, fdsec.ErrDamaged), errors.Is(err, fdsec.ErrUnsupported):
			backupContainerClass(err)
			return "", nil, fdsecHumanizeError(err)
		default:
			return "", nil, backupVerifyReadError(container, err)
		}
	}
	fmt.Print(fdsecEndProgress())
	return tmp, sb, nil
}
