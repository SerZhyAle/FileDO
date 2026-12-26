package inspectrule

import "testing"

// The matcher of the index must answer exactly what MatchName answers the walk.
func TestMatcherAgreesWithMatchName(t *testing.T) {
	patterns := []string{"", "*", "**", "a.go", "*.go", "a*", "*a*", "a*o", "?.go", "[ab].go", "x[1]*", "d[1]/*", "*.g?", "ö*", "*ß",
		"dir/*", "*/a.go", "d*/*.go", "nothing"}
	names := []string{"a", "a.go", "A.GO", "b.Go", "ab.gox", "xa.go", "go", ".go", "Öl.txt", "GROß", "K.go", "İ", "x[1].go", "x1.go"}
	dirs := []string{"", "Dir", "d/e", "d[1]"}
	check := func(set []string) {
		m := NewMatcher(set)
		for _, dir := range dirs {
			for _, name := range names {
				rel := name
				if dir != "" {
					rel = dir + "/" + name
				}
				got := m.Name(name) || m.WantsPath() && m.Path(dir, name)
				if want := MatchName(set, name, rel); got != want {
					t.Errorf("patterns %q, %q: got %v, want %v", set, rel, got, want)
				}
			}
		}
	}
	for _, c := range []struct{ pattern, name string }{{"x[1]*", "x[1].go"}, {"x[1]*", "x1.go"}, {"[ab].go", "A.GO"}} {
		if !NewMatcher([]string{c.pattern}).Name(c.name) {
			t.Errorf("%q does not take %q", c.pattern, c.name)
		}
	}
	check(nil)
	for _, p := range patterns {
		check([]string{p})
		check([]string{p, "*.txt"})
		check([]string{p, "d/*"})
	}
}
