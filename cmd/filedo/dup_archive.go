package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"filedo/backupzip"
	"filedo/fdsec"
	"filedo/fileduplicates"
	"filedo/fsx"
)

// Test seam (nil in shipped code): called on the uncommitted partial zip right
// before VerifyArchive so tests can simulate archive corruption and prove zero
// duplicates are deleted (FILEDO-0332).
var dupArchiveBeforeVerify func(partialPath string)

type dupArchiveDest struct {
	stem          string
	zipPath       string
	containerPath string
	finalPath     string
}

func dupArchiveDefaultDir(roots []string) (string, error) {
	if len(roots) > 0 && strings.TrimSpace(roots[0]) != "" {
		clean := filepath.Clean(roots[0])
		if abs, err := fsx.Abs(clean); err == nil {
			clean = abs
		}
		parent := filepath.Dir(clean)
		if parent != "" && !strings.EqualFold(parent, clean) {
			if st, err := os.Stat(parent); err == nil && st.IsDir() {
				return parent, nil
			}
		}
	}
	return os.Getwd()
}

func dupArchiveAutoZipPath(dir, stem string, sealed, keepZip bool) string {
	ts := time.Now().Format("0601021504")
	for n := 0; n < 10000; n++ {
		name := stem + "-" + ts + ".zip"
		if n > 0 {
			name = fmt.Sprintf("%s-%s_%d.zip", stem, ts, n)
		}
		zipCand := filepath.Join(dir, name)
		contCand := strings.TrimSuffix(zipCand, ".zip") + fdsecExtension
		zipTaken := (!sealed || keepZip) && pathExistsLstat(zipCand)
		contTaken := sealed && pathExistsLstat(contCand)
		if !zipTaken && !contTaken {
			return zipCand
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%s-%d.zip", stem, ts, time.Now().UnixNano()))
}

func pathExistsLstat(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// resolveDupArchiveDestination computes and validates the target zip / .fd-sec
// archive path for `check-duplicates archive-del` without writing anything.
func resolveDupArchiveDestination(options fileduplicates.DuplicateOptions, roots []string, victims []fileduplicates.DuplicateFileInfo) (*dupArchiveDest, error) {
	const defaultStem = "duplicates-backup"

	var zipPath string
	rawDest := strings.TrimSpace(options.ArchivePath)
	if rawDest == "" {
		defaultDir, err := dupArchiveDefaultDir(roots)
		if err != nil {
			return nil, err
		}
		zipPath = dupArchiveAutoZipPath(defaultDir, defaultStem, options.ArchiveSealed, options.ArchiveKeepZip)
	} else {
		to, err := fsx.Abs(rawDest)
		if err != nil {
			return nil, err
		}
		st, serr := os.Stat(to)
		switch {
		case serr == nil && st.IsDir():
			zipPath = dupArchiveAutoZipPath(to, defaultStem, options.ArchiveSealed, options.ArchiveKeepZip)
		case serr == nil:
			return nil, backupDestinationRefused("%s already exists; archive-del never replaces an existing file - name a folder or a new file", to)
		case errors.Is(serr, os.ErrNotExist):
			parent := filepath.Dir(to)
			if pst, perr := os.Stat(parent); perr != nil || !pst.IsDir() {
				return nil, exitClassf(11, "the folder %s does not exist; archive-del names an existing folder, or a new file inside one", parent)
			}
			zp, zerr := backupZipPath(to, options.ArchiveSealed)
			if zerr != nil {
				return nil, zerr
			}
			zipPath = zp
		default:
			return nil, serr
		}
	}

	containerPath := strings.TrimSuffix(zipPath, filepath.Ext(zipPath)) + fdsecExtension
	finalPath := zipPath
	if options.ArchiveSealed {
		finalPath = containerPath
	}

	if (!options.ArchiveSealed || options.ArchiveKeepZip) && pathExistsLstat(zipPath) {
		return nil, backupDestinationRefused("%s already exists; archive-del never replaces an existing file", zipPath)
	}
	if options.ArchiveSealed && pathExistsLstat(containerPath) {
		return nil, backupDestinationRefused("%s already exists; archive-del never replaces an existing file", containerPath)
	}

	for _, v := range victims {
		if same, err := sameFilePaths(zipPath, v.Path); err == nil && same {
			return nil, backupDestinationRefused("the archive destination %s is the same file as duplicate %s", zipPath, v.Path)
		}
		if options.ArchiveSealed {
			if same, err := sameFilePaths(containerPath, v.Path); err == nil && same {
				return nil, backupDestinationRefused("the archive destination %s is the same file as duplicate %s", containerPath, v.Path)
			}
		}
	}

	return &dupArchiveDest{
		stem:          defaultStem,
		zipPath:       zipPath,
		containerPath: containerPath,
		finalPath:     finalPath,
	}, nil
}

func dupArchiveFallbackRel(absPath string) string {
	vol := filepath.VolumeName(absPath)
	trimmed := strings.TrimLeft(strings.TrimPrefix(absPath, vol), `\/`)
	if len(vol) == 2 && vol[1] == ':' {
		return strings.ToUpper(vol[:1]) + "-drive/" + filepath.ToSlash(trimmed)
	}
	if strings.HasPrefix(vol, `\\`) {
		parts := splitNonEmpty(strings.TrimPrefix(vol, `\\`))
		prefix := "share"
		if len(parts) > 0 {
			prefix = strings.Join(parts, "/")
		}
		return prefix + "/" + filepath.ToSlash(trimmed)
	}
	return filepath.ToSlash(trimmed)
}

// buildDupArchiveWalked turns the verified duplicate victims into a
// backupzip.Walked preserving relative paths across single-root and multi-root
// scans without case-folded collisions.
func buildDupArchiveWalked(victims []fileduplicates.DuplicateFileInfo, roots []string) (backupzip.Walked, error) {
	var w backupzip.Walked
	absRoots := make([]string, 0, len(roots))
	for _, r := range roots {
		if strings.TrimSpace(r) == "" {
			continue
		}
		if a, err := fsx.Abs(r); err == nil {
			absRoots = append(absRoots, filepath.Clean(a))
		} else {
			absRoots = append(absRoots, filepath.Clean(r))
		}
	}

	var baseAnchor string
	if len(absRoots) == 1 {
		baseAnchor = absRoots[0]
	} else if len(absRoots) > 1 {
		baseAnchor = commonArchiveAncestor(absRoots)
	} else if len(victims) > 0 {
		parents := make([]string, 0, len(victims))
		for _, v := range victims {
			parents = append(parents, filepath.Dir(filepath.Clean(v.Path)))
		}
		baseAnchor = commonArchiveAncestor(parents)
	}

	used := make(map[string]bool, len(victims))
	for _, v := range victims {
		absPath := filepath.Clean(v.Path)
		if a, err := fsx.Abs(absPath); err == nil {
			absPath = a
		}
		fi, err := os.Lstat(absPath)
		if err != nil {
			return backupzip.Walked{}, fmt.Errorf("cannot read duplicate %s before archiving: %w", absPath, err)
		}
		if !fi.Mode().IsRegular() {
			return backupzip.Walked{}, fmt.Errorf("duplicate %s is no longer a regular file", absPath)
		}

		rel := ""
		if baseAnchor != "" {
			if r, rerr := filepath.Rel(baseAnchor, absPath); rerr == nil && r != "" && r != "." && !strings.HasPrefix(r, "..") {
				rel = filepath.ToSlash(r)
			}
		}
		if rel == "" {
			rel = dupArchiveFallbackRel(absPath)
		}
		rel = strings.Trim(filepath.ToSlash(rel), "/")
		key := strings.Map(unicode.ToUpper, rel)
		if used[key] {
			rel = strings.Trim(dupArchiveFallbackRel(absPath), "/")
			key = strings.Map(unicode.ToUpper, rel)
		}
		if used[key] {
			return backupzip.Walked{}, backupSourceRefused("two duplicates map to the same archive entry %q", rel)
		}
		parts := archivePathParts(rel)
		if len(parts) == 0 {
			return backupzip.Walked{}, backupSourceRefused("cannot assign an archive entry path for %s", absPath)
		}
		for _, part := range parts {
			if cerr := backupzip.CheckName(part); cerr != nil {
				return backupzip.Walked{}, backupSourceRefused("cannot store %s in a portable zip archive: %v", absPath, cerr)
			}
		}
		used[key] = true

		w.Entries = append(w.Entries, backupzip.Entry{
			Rel:     rel,
			Path:    absPath,
			Dir:     false,
			Size:    fi.Size(),
			ModTime: fi.ModTime(),
			Attrs:   fsx.AttrsOf(fi),
		})
		w.Files++
		w.Bytes += fi.Size()
	}
	return w, nil
}

// runDupArchivePackAndVerify packs all verified duplicate victims into a plain
// zip or sealed .fd-sec container and runs full read-back verification before
// committing the archive and allowing any duplicate removal (FILEDO-0332).
func runDupArchivePackAndVerify(options fileduplicates.DuplicateOptions, victims []fileduplicates.DuplicateFileInfo, roots []string) (fileduplicates.ArchiveSummary, error) {
	var empty fileduplicates.ArchiveSummary
	if len(victims) == 0 {
		return empty, nil
	}

	dest, err := resolveDupArchiveDestination(options, roots, victims)
	if err != nil {
		return empty, err
	}

	var cred fdsec.Credential
	if options.ArchiveSealed {
		var ca credArg
		if options.ArchiveCred != "" {
			parsed, ok := credentialToken(options.ArchiveCred)
			if !ok {
				return empty, exitClassf(10, "invalid credential token %q for archive-del sec", options.ArchiveCred)
			}
			ca = parsed
		}
		cred, err = resolveCredential(ca, true, "Password for duplicate backup container (no echo; empty = obfuscation only, no secrecy): ")
		if err != nil {
			return empty, err
		}
		if len(cred) == 0 {
			fmt.Println("Note: the password is EMPTY - the sealed duplicate archive is obfuscation only, with no secrecy: anyone can open it.")
		}
	}

	w, err := buildDupArchiveWalked(victims, roots)
	if err != nil {
		return empty, err
	}

	level, saving := options.ArchiveLevel, 0.0
	if level < 0 {
		runStep("probe", "Choosing duplicate backup zip density")
		p, perr := backupzip.Probe(w, nil, guardBudgetStop())
		if errors.Is(perr, backupzip.ErrStopped) {
			if guardTimeBudgetExpired() && !runStopRequested() {
				return empty, guardBudgetErr("stopped while probing duplicate backup density; zero duplicates deleted")
			}
			return empty, backupStopped("stopped before archiving duplicates; zero duplicates deleted")
		}
		if perr != nil {
			return empty, perr
		}
		level, saving = p.Level, p.ChosenSaving()
	}
	if saving < 0 || level == 0 {
		saving = 0
	}

	projected := int64(float64(w.Bytes)*(1-saving/100)) + int64(len(w.Entries))*256 + 4096
	need := projected
	if options.ArchiveSealed {
		need = 2*projected + 64<<10
	}
	if free, ferr := fdsecFreeSpaceFor(filepath.Dir(dest.zipPath)); ferr == nil && free < need {
		return empty, exitClassf(13, "%s has %s free and the duplicate backup archive needs about %s; free space or name another destination",
			filepath.Dir(dest.zipPath), formatBytes(uint64(free)), formatBytes(uint64(need)))
	}

	runStep("archive", "Packing duplicate backup archive")
	packOpts := backupzip.PackOptions{
		Level:       level,
		Name:        dest.stem,
		Stop:        guardBudgetStop(),
		Keep:        true,
		Workers:     workersForPaths(WorkloadBackupCPU, filepath.Dir(dest.zipPath)),
		ReadWorkers: workersForPaths(WorkloadCPURead, victims[0].Path),
		BufferSize:  scaledBufferSize(1<<20, 4<<20, 64<<10),
	}
	if globalInterruptHandler != nil {
		packOpts.RegisterCleanup = func(cleanup func()) func() {
			return globalInterruptHandler.AddCleanup(func() {
				if globalInterruptHandler.IsForceExit() {
					cleanup()
				}
			})
		}
	}
	if isTurboMode() {
		packOpts.MaxParallelFileSize = 64 << 20
		packOpts.MaxInFlightBytes = 512 << 20
	} else if isBackgroundMode() {
		packOpts.Workers = 1
		packOpts.ReadWorkers = 1
	}
	if isVerifiedMode() {
		packOpts.OnFlushed = func(partialPath string, sum [sha256.Size]byte, size int64) error {
			return verifyWrittenFile(context.Background(), partialPath, sum, size)
		}
	}

	res, err := backupzip.Pack(dest.zipPath, w, packOpts)
	if err != nil {
		if errors.Is(err, backupzip.ErrStopped) {
			if guardTimeBudgetExpired() && !runStopRequested() {
				return empty, guardBudgetErr(fmt.Sprintf("packed %d of %d duplicate(s); partial archive discarded and zero duplicates deleted", res.Files, w.Files))
			}
			return empty, backupStopped("stopped while packing duplicates; partial archive discarded and zero duplicates deleted")
		}
		return empty, fmt.Errorf("failed to pack duplicate backup archive (zero duplicates deleted): %w", err)
	}

	partialPath := res.Path
	partialUnregister := func() {}
	if globalInterruptHandler != nil {
		partialUnregister = globalInterruptHandler.AddCleanup(func() {
			if globalInterruptHandler.IsForceExit() {
				_ = os.Remove(partialPath)
			}
		})
		defer partialUnregister()
	}

	runStep("verify", "Verifying duplicate backup archive before deletion")
	if dupArchiveBeforeVerify != nil {
		dupArchiveBeforeVerify(partialPath)
	}
	vres, verr := backupzip.VerifyArchive(partialPath, backupzip.VerifyArchiveOptions{
		Stop:    guardBudgetStop(),
		Workers: workersForPaths(WorkloadBackupCPU, partialPath),
	})
	if verr == nil && (vres.Files != res.Files || vres.Bytes != res.Bytes) {
		verr = fmt.Errorf("%w: duplicate backup archive holds %d file(s) and %d bytes, expected %d file(s) and %d bytes",
			backupzip.ErrVerify, vres.Files, vres.Bytes, res.Files, res.Bytes)
	}
	if verr != nil {
		partialUnregister()
		_ = os.Remove(partialPath)
		switch {
		case errors.Is(verr, backupzip.ErrStopped):
			if guardTimeBudgetExpired() && !runStopRequested() {
				return empty, guardBudgetErr("stopped during duplicate archive verification; partial archive discarded and zero duplicates deleted")
			}
			return empty, backupStopped("verification stopped; partial archive discarded and zero duplicates deleted")
		case errors.Is(verr, backupzip.ErrVerify), errors.Is(verr, backupzip.ErrChecksum), errors.Is(verr, backupzip.ErrHostileEntry):
			return empty, defectf("duplicate backup archive verification failed (%v); partial archive discarded and zero duplicates deleted", verr)
		default:
			return empty, backupVerifyReadError(partialPath, verr)
		}
	}

	var archiveBytes int64 = res.Size
	var keptZipPath string
	if options.ArchiveSealed {
		runStep("seal", "Sealing verified duplicate zip into .fd-sec container")
		zfi, zerr := os.Stat(partialPath)
		if zerr != nil {
			partialUnregister()
			_ = os.Remove(partialPath)
			return empty, zerr
		}
		meta := fdsecMetadataFromStat(zfi)
		meta.Name = filepath.Base(dest.zipPath)
		sealUnregister := func() {}
		if globalInterruptHandler != nil {
			sealUnregister = globalInterruptHandler.AddCleanup(func() {
				if globalInterruptHandler.IsForceExit() {
					removeFdsecPartials(dest.containerPath)
					_ = os.Remove(partialPath)
				}
			})
			defer sealUnregister()
		}

		removeOldFdsecPartials(dest.containerPath)
		info, serr := fdsec.PackFile(dest.containerPath, partialPath, meta, cred, fdsec.Params{}, newFdsecTracker("seal", zfi.Size()), fdsecStreamStop(), fdsecReadBackVerifyOpt())
		if fdsecStopped(serr) {
			partialUnregister()
			sealUnregister()
			_ = os.Remove(partialPath)
			return empty, backupStopped(fdsecEndProgress() + "sealed duplicate container cancelled; zero duplicates deleted")
		}
		if serr != nil {
			partialUnregister()
			sealUnregister()
			_ = os.Remove(partialPath)
			return empty, fmt.Errorf("failed to seal duplicate backup archive (zero duplicates deleted): %w", serr)
		}
		sealUnregister()
		if options.ArchiveKeepZip {
			partialUnregister()
			if kerr := renameNoReplaceWithLockRetry(nil, partialPath, dest.zipPath); kerr != nil {
				_ = os.Remove(partialPath)
				return empty, fmt.Errorf("sealed duplicate archive written to %s, but keeping the zip failed (zero duplicates deleted): %w", dest.containerPath, kerr)
			}
			keptZipPath = dest.zipPath
		} else {
			partialUnregister()
			_ = os.Remove(partialPath)
		}
		archiveBytes = info.TotalLen
	} else {
		if guardBudgetStop()() {
			partialUnregister()
			_ = os.Remove(partialPath)
			if guardTimeBudgetExpired() && !runStopRequested() {
				return empty, guardBudgetErr("stopped before committing verified duplicate archive; partial archive discarded and zero duplicates deleted")
			}
			return empty, backupStopped("stopped before committing duplicate archive; zero duplicates deleted")
		}
		partialUnregister()
		if rerr := renameNoReplaceWithLockRetry(nil, partialPath, dest.zipPath); rerr != nil {
			_ = os.Remove(partialPath)
			return empty, fmt.Errorf("failed to commit verified duplicate archive (zero duplicates deleted): %w", rerr)
		}
		if st, serr := os.Stat(dest.finalPath); serr == nil {
			archiveBytes = st.Size()
		}
	}

	runArtifact("archive", dest.finalPath)
	recordReceiptFileFromDisk("archived", summarizeTargetList(roots), dest.finalPath, true)
	if keptZipPath != "" {
		runArtifact("zip", keptZipPath)
		recordReceiptFileFromDisk("archived", summarizeTargetList(roots), keptZipPath, true)
	}
	fmt.Printf("Verified duplicate backup archive -> %s (%d file(s), %s -> %s)\n",
		dest.finalPath, res.Files, formatBytes(uint64(res.Bytes)), formatBytes(uint64(archiveBytes)))

	return fileduplicates.ArchiveSummary{
		Path:         dest.finalPath,
		KeptZipPath:  keptZipPath,
		Sealed:       options.ArchiveSealed,
		Verified:     true,
		Level:        level,
		FileCount:    res.Files,
		SourceBytes:  res.Bytes,
		ArchiveBytes: archiveBytes,
	}, nil
}
