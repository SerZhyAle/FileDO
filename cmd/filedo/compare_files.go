package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// compareTwoFiles answers whether two files hold the same bytes (FILEDO-1172).
// For a tree a pair of one name and one size counts as the same unless --by-hash
// asks for more; two files named by hand may have any names, so their content is
// always read, up to the first difference. --strict turns the answer into the verdict.
func compareTwoFiles(src, dst string, srcInfo, dstInfo os.FileInfo, extraArgs []string) error {
	opts, extra := splitCompareArgs(extraArgs)
	if syncPlanRequested(extraArgs) || len(extra) > 0 {
		return exitClassf(10, "compare: two files are only compared; del and --sync-plan work on folders")
	}
	if aerr := refuseAtomicOnReadOnly("compare", "comparing two files is read-only"); aerr != nil {
		return aerr
	}
	if isDryRun() {
		return refuseDryRunOnReadOnly("compare", "comparing two files is read-only")
	}
	if err := refusePlanOutUnsupported("compare"); err != nil {
		return err
	}
	if scope := activeGuardrails().scope(); scope.MaxFiles > 0 || scope.MaxBytes > 0 {
		return exitClassf(10, "compare without delete/del is read-only and does not support --max-files or --max-bytes")
	}

	fmt.Printf("Comparing two files..\n  Source: %s\n  Target: %s\n\n", src, dst)
	same := os.SameFile(srcInfo, dstInfo)
	if !same && srcInfo.Size() == dstInfo.Size() {
		var err error
		if same, err = filesHoldSameBytes(src, dst); errors.Is(err, errRunStopped) {
			if guardTimeBudgetExpired() && !runStopRequested() {
				return guardBudgetErr("read part of the two files")
			}
			return nil // the run says it was stopped, and judges nothing
		} else if err != nil {
			return fmt.Errorf("compare could not read both files: %w", err)
		}
	}
	var sameFiles, differentFiles int64 = 1, 0
	if !same {
		sameFiles, differentFiles = 0, 1
	}
	runNumber("onlyInSource", int64(0))
	runNumber("onlyInTarget", int64(0))
	runNumber("differentFiles", differentFiles)
	runNumber("sameFiles", sameFiles)
	runNumber("totalSource", int64(1))
	runNumber("totalTarget", int64(1))
	if same {
		fmt.Printf("The two files hold the same bytes (%s).\n", formatBytesShort(uint64(srcInfo.Size())))
		return nil
	}
	fmt.Printf("The two files differ (%s, %s).\n", formatBytesShort(uint64(srcInfo.Size())), formatBytesShort(uint64(dstInfo.Size())))
	if !opts.strict {
		return nil
	}
	runItem("differ", filepath.Base(dst), "differs between source and target")
	return recordedDefect("compare-differs", "the two files differ (--strict)", map[string]interface{}{
		"onlyInSource": int64(0), "onlyInTarget": int64(0),
		"differentFiles": differentFiles, "sameFiles": sameFiles,
		"totalSource": int64(1), "totalTarget": int64(1),
	})
}

// filesHoldSameBytes reads both files side by side until they differ or end.
func filesHoldSameBytes(a, b string) (bool, error) {
	fa, err := openFileWithLockRetry(nil, a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := openFileWithLockRetry(nil, b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	bufA, bufB := make([]byte, 1<<20), make([]byte, 1<<20)
	stop := guardBudgetStop()
	for {
		if stop() {
			return false, errRunStopped
		}
		na, ea := io.ReadFull(fa, bufA)
		nb, eb := io.ReadFull(fb, bufB)
		endA := ea == io.EOF || ea == io.ErrUnexpectedEOF
		endB := eb == io.EOF || eb == io.ErrUnexpectedEOF
		if ea != nil && !endA {
			return false, ea
		}
		if eb != nil && !endB {
			return false, eb
		}
		if !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		if endA || endB {
			return endA && endB, nil
		}
	}
}
