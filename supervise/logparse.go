// Package supervise runs an external program under supervision: its combined output goes to a capped log, the last
// lines and the lines that look like errors are kept for a short summary, and the whole process tree is bounded by
// wall-clock and silence limits (FILEDO-0947).
package supervise

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"

	"filedo/lazyre"
)

const (
	// DefaultMaxLogBytes is the log cap when the caller sets none.
	DefaultMaxLogBytes = 50 * 1024 * 1024
	// DefaultTailLines is how many last lines the summary keeps.
	DefaultTailLines = 20
	// DefaultMaxErrorLines is how many matched error lines the summary keeps.
	DefaultMaxErrorLines = 20

	// maxLineBytes bounds what one line may hold in memory. The log still gets every byte.
	maxLineBytes = 8 * 1024

	// analyzerChunkBytes is the largest slice copied into one item of the async analysis queue.
	analyzerChunkBytes = 64 * 1024
	// analyzerQueueChunks bounds how many chunks may wait for analysis per stream (4 MiB max).
	analyzerQueueChunks = 64
	// pooledChunkMinBytes avoids borrowing a 64 KiB buffer from the pool for tiny writes.
	pooledChunkMinBytes = 4 * 1024
)

type queuedChunk struct {
	data    []byte
	poolBuf *[]byte
}

var chunkPool = sync.Pool{
	New: func() any {
		b := make([]byte, analyzerChunkBytes)
		return &b
	},
}

// ErrBadPattern marks a caller-supplied error pattern that is not a valid regular expression.
var ErrBadPattern = errors.New("invalid error pattern")

// ErrorLine is one output line that matched an error pattern. Line is 1-based.
type ErrorLine struct {
	Line int    `json:"line"`
	Text string `json:"text"`
	// Stream is "stdout" or "stderr" when the run keeps them apart; Line then counts in that stream's log.
	Stream string `json:"stream,omitempty"`
}

var builtinPatterns = sync.OnceValue(func() []*regexp.Regexp {
	return []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(errors?|fatal|exception|failed|failures?)\b`),
		regexp.MustCompile(`\bFAIL\b`),
		// TypeError, NullReferenceException, ParserError
		regexp.MustCompile(`\b\w+(Error|Exception)\b`),
		regexp.MustCompile(`^panic:`),
		regexp.MustCompile(`^npm ERR!`),
		regexp.MustCompile(`^Traceback \(most recent call last\)`),
	}
})

// benignCounts are the "nothing went wrong" summaries. They are cut out of a line before the built-in patterns look
// at it, so "0 errors, 3 failed" still matches.
var benignCounts = lazyre.New(`(?i)\b0\s+(error\(s\)|errors?\b|failed\b|failures?\b)|\b(fail|failed|failures|errors?)\b\s*[:=]?\s*0\b`)

func compilePatterns(patterns []string) ([]*regexp.Regexp, error) {
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("%w %q: %v", ErrBadPattern, p, err)
		}
		compiled = append(compiled, re)
	}
	return compiled, nil
}

// collector is the sink of one output stream of the child. It never fails a Write, so the pipe keeps draining
// whatever happens to the log. Two streams kept apart share one summary.
type collector struct {
	*summary

	log     io.Writer
	maxLog  int64
	written int64
	logErr  error

	truncated bool
	stream    string // empty when one collector takes the whole output

	lines   int
	partial []byte
	open    bool // a line has started and not ended yet

	gate   sync.Mutex // held by Write, seal, isSealed, and finish
	sealed bool       // output that comes now is read and dropped
	closed bool       // finish has closed chunks (or flushed the synchronous partial line)

	// When startAsync is called, Write writes the log and enqueues chunks into this bounded channel while one
	// goroutine runs parseBytes and flushes any trailing partial line.
	chunks chan queuedChunk
	done   chan struct{}
}

// seal ends the collecting while the pipe is still being read: after it, the log and the summary do not change.
func (c *collector) seal() {
	c.gate.Lock()
	defer c.gate.Unlock()
	c.sealed = true
}

func (c *collector) isSealed() bool {
	c.gate.Lock()
	defer c.gate.Unlock()
	return c.sealed
}

// startAsync decouples line analysis from Write behind a bounded queue so pipe draining and log writing do not
// wait on line scanning. Call before the first Write; finish drains every queued byte and waits for completion.
func (c *collector) startAsync() {
	c.gate.Lock()
	if c.chunks != nil || c.closed {
		c.gate.Unlock()
		return
	}
	ch := make(chan queuedChunk, analyzerQueueChunks)
	done := make(chan struct{})
	c.chunks = ch
	c.done = done
	c.gate.Unlock()

	go func() {
		defer close(done)
		for item := range ch {
			c.parseBytes(item.data)
			if item.poolBuf != nil {
				chunkPool.Put(item.poolBuf)
			}
		}
		if c.open {
			c.mu.Lock()
			c.processLineLocked(c.partial)
			c.mu.Unlock()
			c.partial = c.partial[:0]
			c.open = false
		}
	}()
}

// summary is what the short answer keeps of the lines of every stream.
type summary struct {
	mu sync.Mutex

	custom    []*regexp.Regexp
	maxErrors int
	errorsHit []ErrorLine
	errCount  int

	// tail holds reusable raw line buffers (trailing CR already trimmed); UTF-8 conversion runs lazily in tailLines.
	tail     [][]byte
	tailNext int
	tailMax  int
}

func newCollector(log io.Writer, maxLog int64, tailLines, maxErrors int, custom []*regexp.Regexp) *collector {
	if maxLog <= 0 {
		maxLog = DefaultMaxLogBytes
	}
	if tailLines <= 0 {
		tailLines = DefaultTailLines
	}
	if maxErrors <= 0 {
		maxErrors = DefaultMaxErrorLines
	}
	return &collector{log: log, maxLog: maxLog,
		summary: &summary{tailMax: tailLines, maxErrors: maxErrors, custom: custom}}
}

// split returns the collector of stderr, which has its own log and line numbers and feeds c's summary; c becomes the
// collector of stdout. It is called before either one takes output.
func (c *collector) split(log io.Writer) *collector {
	c.stream = "stdout"
	return &collector{summary: c.summary, log: log, maxLog: c.maxLog, stream: "stderr"}
}

func (c *collector) Write(p []byte) (int, error) {
	c.gate.Lock()
	defer c.gate.Unlock()
	if c.sealed || c.closed {
		return len(p), nil
	}
	c.writeLog(p)
	if len(p) == 0 {
		return 0, nil
	}
	if c.chunks != nil {
		c.enqueueLocked(p)
		return len(p), nil
	}
	c.parseBytes(p)
	return len(p), nil
}

func (c *collector) enqueueLocked(p []byte) {
	for len(p) > 0 {
		n := min(len(p), analyzerChunkBytes)
		sub := p[:n]
		p = p[n:]
		var item queuedChunk
		if n >= pooledChunkMinBytes {
			bp := chunkPool.Get().(*[]byte)
			copy(*bp, sub)
			item = queuedChunk{data: (*bp)[:n], poolBuf: bp}
		} else {
			cp := make([]byte, n)
			copy(cp, sub)
			item = queuedChunk{data: cp}
		}
		c.chunks <- item
	}
}

func (c *collector) writeLog(p []byte) {
	if room := c.maxLog - c.written; int64(len(p)) > room {
		c.truncated = true
		p = p[:room]
	}
	if len(p) == 0 || c.logErr != nil {
		return
	}
	n, err := c.log.Write(p)
	c.written += int64(n)
	c.logErr = err
}

func (c *collector) parseBytes(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for rest := p; len(rest) > 0; {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			c.keep(rest)
			return
		}
		if !c.open {
			line := rest[:i]
			if len(line) > maxLineBytes {
				line = line[:maxLineBytes]
			}
			c.processLineLocked(line)
		} else {
			c.keep(rest[:i])
			c.processLineLocked(c.partial)
			c.partial = c.partial[:0]
			c.open = false
		}
		rest = rest[i+1:]
	}
}

func (c *collector) keep(p []byte) {
	if len(p) == 0 {
		return
	}
	c.open = true
	if room := maxLineBytes - len(c.partial); len(p) > room {
		p = p[:room]
	}
	c.partial = append(c.partial, p...)
}

func (c *collector) processLineLocked(raw []byte) {
	c.lines++
	if len(raw) > 0 && raw[len(raw)-1] == '\r' {
		raw = raw[:len(raw)-1]
	}
	c.appendTailLocked(raw)
	if len(c.custom) == 0 && !maybeBuiltinError(raw) {
		return
	}
	text := strings.ToValidUTF8(string(raw), "\uFFFD")
	if c.isError(text) {
		c.errCount++
		if len(c.errorsHit) < c.maxErrors {
			c.errorsHit = append(c.errorsHit, ErrorLine{Line: c.lines, Text: text, Stream: c.stream})
		}
	}
}

func (c *collector) appendTailLocked(raw []byte) {
	if len(c.tail) < c.tailMax {
		cp := make([]byte, len(raw))
		copy(cp, raw)
		c.tail = append(c.tail, cp)
		return
	}
	dst := c.tail[c.tailNext]
	if cap(dst) < len(raw) {
		dst = make([]byte, len(raw))
	} else {
		dst = dst[:len(raw)]
	}
	copy(dst, raw)
	c.tail[c.tailNext] = dst
	c.tailNext = (c.tailNext + 1) % c.tailMax
}

func hasPrefix[T ~[]byte | ~string](s T, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		if s[i] != prefix[i] {
			return false
		}
	}
	return true
}

// maybeBuiltinError is a fast, allocation-free pre-filter for builtinPatterns. Every line that matches any
// built-in error pattern (even after benignCounts substitution) passes this check.
func maybeBuiltinError[T ~[]byte | ~string](s T) bool {
	n := len(s)
	if n < 4 {
		return false
	}
	switch s[0] {
	case 'p':
		if hasPrefix(s, "panic:") {
			return true
		}
	case 'n':
		if hasPrefix(s, "npm ERR!") {
			return true
		}
	case 'T':
		if hasPrefix(s, "Traceback (most recent call last)") {
			return true
		}
	}
	for i := 0; i <= n-4; i++ {
		switch s[i] | 0x20 {
		case 'e':
			if i+5 <= n && s[i+1]|0x20 == 'r' && s[i+2]|0x20 == 'r' && s[i+3]|0x20 == 'o' && s[i+4]|0x20 == 'r' {
				return true
			}
			if i+9 <= n && s[i+1]|0x20 == 'x' && s[i+2]|0x20 == 'c' && s[i+3]|0x20 == 'e' && s[i+4]|0x20 == 'p' &&
				s[i+5]|0x20 == 't' && s[i+6]|0x20 == 'i' && s[i+7]|0x20 == 'o' && s[i+8]|0x20 == 'n' {
				return true
			}
		case 'f':
			if s[i+1]|0x20 == 'a' {
				if s[i+2]|0x20 == 'i' && s[i+3]|0x20 == 'l' {
					return true
				}
				if i+5 <= n && s[i+2]|0x20 == 't' && s[i+3]|0x20 == 'a' && s[i+4]|0x20 == 'l' {
					return true
				}
			}
		}
	}
	return false
}

func (c *collector) isError(text string) bool {
	for _, re := range c.custom {
		if re.MatchString(text) {
			return true
		}
	}
	if !maybeBuiltinError(text) {
		return false
	}
	rest := text
	if strings.IndexByte(text, '0') >= 0 {
		rest = benignCounts.ReplaceAllString(text, " ")
	}
	for _, re := range builtinPatterns() {
		if re.MatchString(rest) {
			return true
		}
	}
	return false
}

// finish drains any queued async chunks and closes a last line that had no newline. Safe to call repeatedly.
func (c *collector) finish() {
	c.gate.Lock()
	if c.closed {
		done := c.done
		c.gate.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	c.closed = true
	if c.chunks != nil {
		close(c.chunks)
		done := c.done
		c.gate.Unlock()
		<-done
		return
	}
	if c.open {
		c.mu.Lock()
		c.processLineLocked(c.partial)
		c.mu.Unlock()
		c.partial = c.partial[:0]
		c.open = false
	}
	c.gate.Unlock()
}

func (c *collector) tailLines() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.tail))
	for _, b := range c.tail[c.tailNext:] {
		out = append(out, strings.ToValidUTF8(string(b), "\uFFFD"))
	}
	for _, b := range c.tail[:c.tailNext] {
		out = append(out, strings.ToValidUTF8(string(b), "\uFFFD"))
	}
	return out
}
