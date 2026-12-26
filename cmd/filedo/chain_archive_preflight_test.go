package main

import "testing"

// A chain step takes the same archive forms as a direct call (FILEDO-0539).
func TestPreflightChainArchiveArgs(t *testing.T) {
	accepted := [][]string{
		{"extract", "a.zip", "to", "out", "--entries-from", "list.txt"},
		{"extract", "a.zip", "to", "out", "--replace"},
		{"extract", "a.zip", "--entry", "sub/x.txt", "--out", "x.txt"},
		{"add", "a.zip", "x.txt", "--name-in-archive", "sub/x.txt"},
		{"list", "a.zip"},
		{"test", "a.zip"},
		{"extract", "a.tar.gz", "to", "out", "--replace"},
		{"folder", "to", "a.zip", "verify"},
	}
	for _, args := range accepted {
		if err := preflightChainArchiveArgs(args); err != nil {
			t.Errorf("%q refused: %v", args, err)
		}
	}
	refused := [][]string{
		{"extract", "a.zip", "--entries-from", "list.txt"},
		{"add", "a.zip"},
		{"folder", "--entries-from", "list.txt"},
	}
	for _, args := range refused {
		if preflightChainArchiveArgs(args) == nil {
			t.Errorf("%q accepted", args)
		}
	}
}
