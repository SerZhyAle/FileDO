package diskvolume

import (
	"context"
	"sync"

	"filedo/diskindex"
	"filedo/inspectrule"

	"golang.org/x/sys/windows"
)

// Visit is told about one folder of a walk: its listing, or why it has none.
// Calls do not overlap, and a folder is visited before the folders in it.
type Visit func(dir diskindex.ID, l Listing, err error)

// Walk lists the folders in start and every folder below them with the given
// number of parallel listers. A folder for which skip returns true is neither
// listed nor entered (skip may be nil; it is called like visit). Links are not
// followed. Walk ends with the context's error when it is stopped, and then the
// folders visited so far are not the whole tree.
func Walk(ctx context.Context, root string, start []diskindex.ID, workers int, table *Table, skip func(diskindex.ID) bool, visit Visit) error {
	hint, err := openRoot(root)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(hint)

	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	var queue []diskindex.ID
	queued := map[diskindex.ID]bool{}
	push := func(id diskindex.ID) {
		if !queued[id] && (skip == nil || !skip(id)) {
			queued[id] = true
			queue = append(queue, id)
		}
	}
	for _, id := range start {
		push(id)
	}
	// Wake the listers that wait for work when the walk is stopped.
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		cond.Broadcast()
	})
	defer stop()

	active := 0
	var wg sync.WaitGroup
	for range max(workers, 1) {
		wg.Go(func() {
			buf := newDirBuffer()
			mu.Lock()
			defer mu.Unlock()
			for {
				for len(queue) == 0 && active > 0 && ctx.Err() == nil {
					cond.Wait()
				}
				if len(queue) == 0 || ctx.Err() != nil {
					cond.Broadcast()
					return
				}
				id := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				active++
				mu.Unlock()

				l, err := list(hint, id, table, buf)

				mu.Lock()
				active--
				if ctx.Err() == nil {
					visit(id, l, err)
					if err == nil {
						for _, e := range l.Entries {
							if inspectrule.Classify(e.Attributes, e.ReparseTag) == inspectrule.Folder {
								push(e.ID)
							}
						}
					}
				}
				cond.Broadcast()
			}
		})
	}
	wg.Wait()
	return ctx.Err()
}
