package fsx

import (
	"hash/fnv"
	"path/filepath"
	"strings"
	"sync"
)

// renameQueues lets one rename at a time work on a folder. NTFS makes renames
// between the same two folders wait for each other, and it waits in steps of a
// timer: 0.1 ms a file from one thread, 4-9 ms from four or eight. Renames
// inside one folder and between different pairs of folders do not disturb each
// other, so they are not held up here.
var renameQueues [64]sync.Mutex

// QueueRename waits until no other rename of this process works on the folders
// of src and dst, and returns the function that lets the next one in.
func QueueRename(src, dst string) (done func()) {
	from, to := folderQueue(src), folderQueue(dst)
	if from == to {
		if strings.EqualFold(filepath.Dir(src), filepath.Dir(dst)) {
			return func() {}
		}
		renameQueues[from].Lock()
		return renameQueues[from].Unlock
	}
	first, second := &renameQueues[min(from, to)], &renameQueues[max(from, to)]
	first.Lock()
	second.Lock()
	return func() {
		second.Unlock()
		first.Unlock()
	}
}

func folderQueue(path string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimPrefix(filepath.Dir(path), `\\?\`))))
	return h.Sum32() % uint32(len(renameQueues))
}
