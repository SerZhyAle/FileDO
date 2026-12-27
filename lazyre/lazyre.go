package lazyre

import (
	"regexp"
	"sync"
)

// Regexp compiles a fixed regular expression on first use instead of at
// package initialization time.
type Regexp struct {
	expr string
	once sync.Once
	re   *regexp.Regexp
}

// New returns a lazily compiled regular expression.
func New(expr string) *Regexp {
	return &Regexp{expr: expr}
}

// Get compiles the expression on first call and returns the underlying regexp.
func (l *Regexp) Get() *regexp.Regexp {
	l.once.Do(func() {
		l.re = regexp.MustCompile(l.expr)
	})
	return l.re
}

func (l *Regexp) MatchString(s string) bool {
	return l.Get().MatchString(s)
}

func (l *Regexp) FindStringSubmatch(s string) []string {
	return l.Get().FindStringSubmatch(s)
}

func (l *Regexp) ReplaceAllString(src, repl string) string {
	return l.Get().ReplaceAllString(src, repl)
}

func (l *Regexp) FindAllStringSubmatch(s string, n int) [][]string {
	return l.Get().FindAllStringSubmatch(s, n)
}

func (l *Regexp) FindAllStringSubmatchIndex(s string, n int) [][]int {
	return l.Get().FindAllStringSubmatchIndex(s, n)
}
