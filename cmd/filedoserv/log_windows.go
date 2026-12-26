//go:build windows

package main

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// logLimit bounds the log and its one predecessor together to 5 MB.
const logLimit = 5 << 19

// logger is the service's own log. Nothing written to it may hold a file name.
// A line that repeats the one before it is dropped: a volume that keeps failing
// is polled every second.
type logger struct {
	path  string
	limit int64

	mu   sync.Mutex
	last string
}

func (l *logger) Printf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if len(line) > 1000 {
		line = line[:1000]
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if line == l.last {
		return
	}
	l.last = line
	line = time.Now().Format("2006-01-02 15:04:05 ") + line + "\n"
	if st, err := os.Stat(l.path); err == nil && st.Size()+int64(len(line)) > l.limit {
		if err := os.Rename(l.path, l.path+".old"); err != nil {
			os.Remove(l.path)
		}
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return // there is nowhere else to report it
	}
	defer f.Close()
	_, _ = f.WriteString(line)
}
