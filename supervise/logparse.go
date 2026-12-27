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
)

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

	gate   sync.Mutex // held by Write and seal
	sealed bool       // output that comes now is read and dropped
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

// summary is what the short answer keeps of the lines of every stream.
type summary struct {
	mu sync.Mutex

	custom    []*regexp.Regexp
	maxErrors int
	errorsHit []ErrorLine
	errCount  int

	tail     []string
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
	if c.sealed {
		return len(p), nil
	}
	c.writeLog(p)
	for rest := p; len(rest) > 0; {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			c.keep(rest)
			break
		}
		c.keep(rest[:i])
		c.endLine()
		rest = rest[i+1:]
	}
	return len(p), nil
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

func (c *collector) endLine() {
	c.lines++
	text := strings.ToValidUTF8(strings.TrimSuffix(string(c.partial), "\r"), "\uFFFD")
	c.partial = c.partial[:0]
	c.open = false

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.tail) < c.tailMax {
		c.tail = append(c.tail, text)
	} else {
		c.tail[c.tailNext] = text
		c.tailNext = (c.tailNext + 1) % c.tailMax
	}
	if c.isError(text) {
		c.errCount++
		if len(c.errorsHit) < c.maxErrors {
			c.errorsHit = append(c.errorsHit, ErrorLine{Line: c.lines, Text: text, Stream: c.stream})
		}
	}
}

func (c *collector) isError(text string) bool {
	for _, re := range c.custom {
		if re.MatchString(text) {
			return true
		}
	}
	rest := benignCounts.ReplaceAllString(text, " ")
	for _, re := range builtinPatterns() {
		if re.MatchString(rest) {
			return true
		}
	}
	return false
}

// finish closes a last line that had no newline.
func (c *collector) finish() {
	if c.open {
		c.endLine()
	}
}

func (c *collector) tailLines() []string {
	out := make([]string, 0, len(c.tail))
	out = append(out, c.tail[c.tailNext:]...)
	return append(out, c.tail[:c.tailNext]...)
}
