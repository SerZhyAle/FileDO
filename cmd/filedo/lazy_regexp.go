package main

import (
	"regexp"
	"sync"
)

// lazyRegexp compiles a fixed regular expression on first use instead of at
// package initialization time.
type lazyRegexp struct {
	expr string
	once sync.Once
	re   *regexp.Regexp
}

func newLazyRegexp(expr string) *lazyRegexp {
	return &lazyRegexp{expr: expr}
}

func (l *lazyRegexp) compile() *regexp.Regexp {
	l.once.Do(func() {
		l.re = regexp.MustCompile(l.expr)
	})
	return l.re
}

func (l *lazyRegexp) MatchString(s string) bool {
	return l.compile().MatchString(s)
}

func (l *lazyRegexp) FindStringSubmatch(s string) []string {
	return l.compile().FindStringSubmatch(s)
}

func (l *lazyRegexp) ReplaceAllString(src, repl string) string {
	return l.compile().ReplaceAllString(src, repl)
}

func (l *lazyRegexp) FindAllStringSubmatch(s string, n int) [][]string {
	return l.compile().FindAllStringSubmatch(s, n)
}
