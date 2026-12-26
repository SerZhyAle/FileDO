//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"filedo/fsx"
)

// infoWalkStarted is a test seam: it is called once per full `info` walk.
var infoWalkStarted = func(root string) {}

// infoWalkStopped reports whether the run was asked to stop: the stop file,
// a first Ctrl+C or the handler's cancelled context.
func infoWalkStopped() bool {
	return runStopRequested() || capacityContext().Err() != nil
}

type infoTreeTotals struct {
	size           uint64
	files, folders int64
	accessErrors   bool
}

// walkInfoTree is the full `info` walk of folders and devices. It counts the
// entries below root (and their sizes when withSizes is set), notes entries
// it could not read, and ends with errRunStopped as soon as the run is asked
// to stop, so a partial count is never printed as the tree's size (AUD-10-F1).
func walkInfoTree(root string, withSizes bool) (infoTreeTotals, error) {
	return walkInfoTreeProgress(root, withSizes, nil)
}

// walkInfoTreeProgress runs the full `info` walk and calls onProgress at most
// once every two seconds when provided.
func walkInfoTreeProgress(root string, withSizes bool, onProgress func(t infoTreeTotals, elapsed time.Duration)) (infoTreeTotals, error) {
	infoWalkStarted(root)
	start := time.Now()
	lastProgress := start
	var (
		totalSize    atomic.Uint64
		totalFiles   atomic.Int64
		totalFolders atomic.Int64
		accessErrors atomic.Bool
		progMu       sync.Mutex
	)

	workers := workersForPaths(WorkloadMetadataWalk, root)
	err := walkDirParallel(workers, walkDirTask{dir: root}, infoWalkStopped, os.ReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
		if rerr != nil {
			accessErrors.Store(true)
			return nil, nil
		}
		var (
			subs       []walkDirTask
			dirFiles   int64
			dirFolders int64
			dirSize    uint64
		)
		for _, de := range des {
			if infoWalkStopped() {
				return nil, errRunStopped
			}
			if de.IsDir() {
				dirFolders++
				subs = append(subs, walkDirTask{dir: fsx.Child(task.dir, de.Name())})
			} else {
				dirFiles++
				if withSizes {
					info, ierr := de.Info()
					if ierr != nil {
						accessErrors.Store(true)
						continue
					}
					dirSize += uint64(info.Size())
				}
			}
		}
		if dirSize > 0 {
			totalSize.Add(dirSize)
		}
		if dirFolders > 0 {
			totalFolders.Add(dirFolders)
		}
		if dirFiles > 0 {
			newFiles := totalFiles.Add(dirFiles)
			if onProgress != nil && (newFiles+totalFolders.Load())&0x1ff < dirFiles {
				now := time.Now()
				progMu.Lock()
				if now.Sub(lastProgress) >= 2*time.Second && now.Sub(start) >= 2*time.Second {
					lastProgress = now
					snap := infoTreeTotals{
						size:         totalSize.Load(),
						files:        totalFiles.Load(),
						folders:      totalFolders.Load(),
						accessErrors: accessErrors.Load(),
					}
					onProgress(snap, now.Sub(start))
				}
				progMu.Unlock()
			}
		}
		return subs, nil
	})
	return infoTreeTotals{
		size:         totalSize.Load(),
		files:        totalFiles.Load(),
		folders:      totalFolders.Load(),
		accessErrors: accessErrors.Load(),
	}, err
}

func getFolderInfo(path string, fullScan bool) (FolderInfo, error) {
	stat, err := os.Stat(path)
	if err != nil {
		return FolderInfo{}, err
	}
	if !stat.IsDir() {
		return FolderInfo{}, fmt.Errorf("path is not a directory: %s", path)
	}

	var size uint64
	var fileCount, folderCount int64
	var accessErrors bool

	if fullScan {
		var totals infoTreeTotals
		totals, err = walkInfoTree(path, true)
		if errors.Is(err, errRunStopped) {
			return FolderInfo{}, err
		}
		size, fileCount, folderCount, accessErrors = totals.size, totals.files, totals.folders, totals.accessErrors
	} else {
		entries, err := os.ReadDir(path)
		if err != nil {
			return FolderInfo{}, fmt.Errorf("failed to read directory '%s': %w", path, err)
		}
		for _, entry := range entries {
			if entry.IsDir() {
				folderCount++
			} else {
				fileCount++
				info, err := entry.Info()
				if err == nil {
					size += uint64(info.Size())
				}
			}
		}
	}

	if err != nil && !accessErrors {
		return FolderInfo{}, fmt.Errorf("failed to walk directory '%s': %w", path, err)
	}

	creationTime := getCreationTime(stat)

	// Test read access
	canRead := false
	_, readErr := os.ReadDir(path)
	if readErr == nil {
		canRead = true
	}

	// Write access, asked without writing: info leaves the folder as it was.
	canWrite := dirAcceptsNewFile(path)

	isLink, linkKind, linkTarget := inspectPathLink(path)
	volInfo := queryVolumeInfoForPath(path)

	return FolderInfo{
		Path: path, SubstTarget: volInfo.substTarget,
		VolumeName: volInfo.volumeName, FileSystem: volInfo.fileSystem,
		TotalBytes: volInfo.totalBytes, FreeBytes: volInfo.freeBytes, AvailableBytes: volInfo.availableBytes,
		Size: size, FileCount: fileCount, FolderCount: folderCount, ModTime: stat.ModTime(),
		CreationTime: creationTime, Mode: stat.Mode(), FullScan: fullScan, AccessErrors: accessErrors,
		CanRead: canRead, CanWrite: canWrite,
		IsLink: isLink, LinkKind: linkKind, LinkTarget: linkTarget,
	}, nil
}

func runFolderSpeedTest(folderPath, sizeMBStr string, noDelete, shortFormat bool) error {
	_, err := runSpeedTest("Folder", folderPath, sizeMBStr, noDelete, shortFormat, nil)
	return err
}

// runFolderFill fills the folder's volume through the folder, with the same
// writer the device fill uses - the files `fill verify` reads (SP-0026 CAP-02).
func runFolderFill(folderPath, sizeMBStr string, autoDelete bool) error {
	return runCapacityFill("Folder", folderPath, sizeMBStr, autoDelete, nil)
}

func runFolderFillClean(folderPath string, assumeYes bool) error {
	return runCapacityClean(folderPath, assumeYes, nil)
}

// FolderTester implements FakeCapacityTester for folder testing
type FolderTester struct {
	folderPath string
}

// NewFolderTester creates a new folder tester
func NewFolderTester(folderPath string) *FolderTester {
	return &FolderTester{folderPath: folderPath}
}

func (ft *FolderTester) GetTestInfo() (string, string) {
	return "Folder", ft.folderPath
}

// GetAvailableSpace proves the folder takes a write, then returns the free
// space of its volume (SP-0026 CAP-04: a folder this user cannot write is
// "could not verify", not a fake).
func (ft *FolderTester) GetAvailableSpace() (int64, error) {
	if err := probeWritable(ft.folderPath); err != nil {
		return 0, err
	}
	free, _, err := capacityFreeSpace(ft.folderPath)
	if err != nil {
		return 0, fmt.Errorf("failed to get disk space: %w", err)
	}
	return free, nil
}

func (ft *FolderTester) CleanupTestFile(filePath string) error {
	return os.Remove(filePath)
}

func (ft *FolderTester) GetCleanupCommand() string {
	return cleanupHint(ft.folderPath)
}

func (ft *FolderTester) CreateTestFileContext(ctx context.Context, fileName string, fileSize int64) (string, error) {
	return createTesterFile(ctx, ft.folderPath, fileName, fileSize)
}

// runFolderTest now uses the generic test function
func runFolderTest(folderPath string, autoDelete bool, maxFiles int) error {
	tester := NewFolderTester(folderPath)
	_, err := runGenericFakeCapacityTest(tester, autoDelete, maxFiles, nil)
	return err
}
