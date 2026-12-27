package main

import "filedo/lazyre"

func newLazyRegexp(expr string) *lazyre.Regexp {
	return lazyre.New(expr)
}
