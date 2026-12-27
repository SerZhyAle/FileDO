//go:build windows

package main

import (
	"os"
	"sync"
	"sync/atomic"
)

// parallelForEach executes fn across items using at most workers goroutines.
// When workers <= 1 or len(items) <= 1, it runs inline without spawning goroutines.
func parallelForEach[T any](workers int, items []T, stopped func() bool, fn func(idx int, item T)) {
	n := len(items)
	if n == 0 {
		return
	}
	if workers <= 1 || n == 1 {
		for i, it := range items {
			if stopped != nil && stopped() {
				return
			}
			fn(i, it)
		}
		return
	}
	if workers > n {
		workers = n
	}

	var fb *benchFeedbackController
	if benchWantsFeedback() {
		fb = newBenchFeedbackController(workers)
	}

	var next atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for {
				if stopped != nil && stopped() {
					return
				}
				if fb != nil && !fb.acquire(stopped) {
					return
				}
				idx := int(next.Add(1) - 1)
				if idx >= n {
					if fb != nil {
						fb.release(0, 0)
					}
					return
				}
				fn(idx, items[idx])
				if fb != nil {
					fb.release(0, 1)
				}
			}
		}()
	}
	wg.Wait()
}

type walkDirTask struct {
	dir   string
	rel   string
	depth int
	tag   any
}

// walkDirParallel traverses a directory tree using a bounded LIFO work-stealing stack.
// When workers <= 1, it executes sequentially with zero synchronization overhead.
// visitDir receives the directory's entries (or readErr) and returns subdirectories to descend into.
func walkDirParallel(
	workers int,
	root walkDirTask,
	stopped func() bool,
	readDir func(string) ([]os.DirEntry, error),
	visitDir func(task walkDirTask, des []os.DirEntry, readErr error) ([]walkDirTask, error),
) error {
	return walkDirParallelStack(workers, []walkDirTask{root}, stopped, readDir, visitDir)
}

// walkDirParallelLazy reads and visits root on the calling goroutine first, and calls
// chooseWorkers only if root returned subdirectories to descend into. Flat folders
// therefore never trigger a drive-kind probe or spawn worker goroutines.
func walkDirParallelLazy(
	chooseWorkers func() int,
	root walkDirTask,
	stopped func() bool,
	readDir func(string) ([]os.DirEntry, error),
	visitDir func(task walkDirTask, des []os.DirEntry, readErr error) ([]walkDirTask, error),
) error {
	if readDir == nil {
		readDir = os.ReadDir
	}
	if stopped != nil && stopped() {
		return errRunStopped
	}
	des, rerr := readDir(root.dir)
	if stopped != nil && stopped() {
		return errRunStopped
	}
	subs, verr := visitDir(root, des, rerr)
	if verr != nil {
		return verr
	}
	if stopped != nil && stopped() {
		return errRunStopped
	}
	if len(subs) == 0 {
		return nil
	}
	workers := 1
	if chooseWorkers != nil {
		workers = chooseWorkers()
	}
	stack := make([]walkDirTask, len(subs))
	for i := range subs {
		stack[len(subs)-1-i] = subs[i]
	}
	return walkDirParallelStack(workers, stack, stopped, readDir, visitDir)
}

func walkDirParallelStack(
	workers int,
	stack []walkDirTask,
	stopped func() bool,
	readDir func(string) ([]os.DirEntry, error),
	visitDir func(task walkDirTask, des []os.DirEntry, readErr error) ([]walkDirTask, error),
) error {
	if readDir == nil {
		readDir = os.ReadDir
	}
	if workers <= 1 {
		for len(stack) > 0 {
			if stopped != nil && stopped() {
				return errRunStopped
			}
			t := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			des, rerr := readDir(t.dir)
			if stopped != nil && stopped() {
				return errRunStopped
			}
			subs, verr := visitDir(t, des, rerr)
			if verr != nil {
				return verr
			}
			for i := len(subs) - 1; i >= 0; i-- {
				stack = append(stack, subs[i])
			}
		}
		return nil
	}

	var (
		mu       sync.Mutex
		active   int
		firstErr error
		aborted  bool
	)
	cond := sync.NewCond(&mu)

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				for len(stack) == 0 && active > 0 && !aborted {
					if stopped != nil && stopped() {
						aborted = true
						if firstErr == nil {
							firstErr = errRunStopped
						}
						cond.Broadcast()
						break
					}
					cond.Wait()
				}
				if aborted || (len(stack) == 0 && active == 0) {
					mu.Unlock()
					return
				}
				if stopped != nil && stopped() {
					aborted = true
					if firstErr == nil {
						firstErr = errRunStopped
					}
					cond.Broadcast()
					mu.Unlock()
					return
				}
				t := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				active++
				mu.Unlock()

				des, rerr := readDir(t.dir)
				var subs []walkDirTask
				var verr error
				if stopped != nil && stopped() {
					verr = errRunStopped
				} else {
					subs, verr = visitDir(t, des, rerr)
				}

				mu.Lock()
				active--
				if verr != nil {
					if firstErr == nil {
						firstErr = verr
					}
					aborted = true
					stack = nil
				} else if !aborted {
					for i := len(subs) - 1; i >= 0; i-- {
						stack = append(stack, subs[i])
					}
				}
				cond.Broadcast()
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		return firstErr
	}
	if stopped != nil && stopped() {
		return errRunStopped
	}
	return nil
}

// byteSemaphore bounds total in-flight heap bytes across parallel file operations.
type byteSemaphore struct {
	mu        sync.Mutex
	cond      *sync.Cond
	limit     int64
	used      int64
	cancelled bool
}

func newByteSemaphore(limit int64) *byteSemaphore {
	if limit <= 0 {
		limit = 1
	}
	s := &byteSemaphore{limit: limit}
	s.cond = sync.NewCond(&s.mu)
	return s
}

func (s *byteSemaphore) acquire(n int64, stopped func() bool) bool {
	if n < 0 {
		n = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if s.cancelled || (stopped != nil && stopped()) {
			s.cancelled = true
			s.cond.Broadcast()
			return false
		}
		if s.used == 0 || s.used+n <= s.limit {
			s.used += n
			return true
		}
		s.cond.Wait()
	}
}

func (s *byteSemaphore) release(n int64) {
	if n < 0 {
		n = 0
	}
	s.mu.Lock()
	s.used -= n
	if s.used < 0 {
		s.used = 0
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *byteSemaphore) cancel() {
	s.mu.Lock()
	s.cancelled = true
	s.cond.Broadcast()
	s.mu.Unlock()
}
