package main

import (
	"bytes"
	"sort"
	"strings"
	"testing"
)

// TestCatalogWordParity holds catalogWord to the old byte scan of command-help.json (FILEDO-1683):
// every text between two adjacent quote bytes of the catalogue, and fixtures of names, passwords,
// quotes, spaces and control bytes. A word the old scan refused must stay refused.
func TestCatalogWordParity(t *testing.T) {
	oldScan := func(w string) bool {
		return bytes.Contains(commandHelpCatalogBytes(), []byte(`"`+w+`"`))
	}
	if !sort.StringsAreSorted(catalogWordList) {
		t.Fatal("catalogWordList is not sorted by UTF-8 bytes")
	}
	pieces := strings.Split(string(commandHelpCatalogBytes()), `"`)
	words := make([]string, 0, len(pieces))
	distinct := map[string]bool{}
	for i := 1; i < len(pieces)-1; i++ {
		words = append(words, pieces[i])
		distinct[pieces[i]] = true
	}
	if len(distinct) != len(catalogWordList) {
		t.Errorf("catalogWordList has %d words, the catalogue has %d distinct texts between quotes", len(catalogWordList), len(distinct))
	}
	fixtures := []string{"", "read-text", "read", "read text", "Read-Text", "hunter2", "John",
		"copy", "--?", " read-text", "read-text ", "readtext", "a\"b", `a", "b`, "\x00", "a\x00b",
		"ab\u00e9", "read-text\n", "\\", `\"read-text\"`}
	for _, w := range append(words, fixtures...) {
		if got, want := catalogWord(w), oldScan(w); got != want {
			t.Errorf("catalogWord(%q) = %v, the old scan says %v", w, got, want)
		}
	}
}
