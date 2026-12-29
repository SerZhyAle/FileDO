package inspectrule

import (
	"slices"
	"strings"
	"testing"
)

// The matcher of the index must answer exactly what MatchName answers the walk.
func TestMatcherAgreesWithMatchName(t *testing.T) {
	patterns := []string{"", "*", "**", "a.go", "*.go", "a*", "*a*", "a*o", "?.go", "[ab].go", "x[1]*", "d[1]/*", "*.g?", "ö*", "*ß",
		"dir/*", "*/a.go", "d*/*.go", "nothing",
		"**/a.go", "**/*.go", "d/**", "d/**/a.go", "**/e/**/*.go", "./d/**/*.go", "a**o", "**/", "d/**/",
		"*.{go,txt}", "{dir/*,a.go}", "d/**/{a,b}.go", "{ab}.go", "[{,}]*", "{a", "a}"}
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

// Every way a pattern reaches a filter gives the rows named here: as written, and
// spelled out by ExpandPattern.
func TestPathGlobs(t *testing.T) {
	tree := []string{"a.ts", "a.tsx", "b.go", "c.md", "src/a.ts", "src/x/a.ts", "src/x/y/a.ts", "src/x/y/b.tsx", "src/x/n.md",
		"other/a.ts", "mysrc/a.ts", "src2/x/a.ts", "{guid}.txt", "k{a,b}.txt", "x[1].txt", "x1.txt"}
	for _, c := range []struct{ pattern, want string }{
		{"src/**/*.ts", "src/a.ts src/x/a.ts src/x/y/a.ts"},
		{`.\SRC\**\*.ts`, "src/a.ts src/x/a.ts src/x/y/a.ts"},
		{"./src/**/*.ts", "src/a.ts src/x/a.ts src/x/y/a.ts"},
		{"src/**/a.ts", "src/a.ts src/x/a.ts src/x/y/a.ts"},
		{"src/**/**/a.ts", "src/a.ts src/x/a.ts src/x/y/a.ts"},
		{"src/**/y/**/a.ts", "src/x/y/a.ts"},
		{"**/src/x/*.md", "src/x/n.md"},
		{"**/x/a.ts", "src/x/a.ts src2/x/a.ts"},
		{"**/*.tsx", "a.tsx src/x/y/b.tsx"},
		{"**/b.go", "b.go"},
		{"src/**", "src/a.ts src/x/a.ts src/x/y/a.ts src/x/y/b.tsx src/x/n.md"},
		{"src/**/*.{tsx,md}", "src/x/y/b.tsx src/x/n.md"},
		{"*.{go,md}", "b.go c.md src/x/n.md"},
		{"{src/x/*.md,b.{go,rs}}", "b.go src/x/n.md"},
		{"a.ts{,x}", "a.ts a.tsx src/a.ts src/x/a.ts src/x/y/a.ts other/a.ts mysrc/a.ts src2/x/a.ts"},
		// What a pattern without either form meant stays: a star goes over a slash,
		// brackets also fit a name spelled with them, and so does {guid}.
		{"src/*.ts", "src/a.ts src/x/a.ts src/x/y/a.ts"},
		{"{guid}*", "{guid}.txt"},
		{"k[{]a,b[}].txt", "k{a,b}.txt"},
		{"x[1].txt", "x[1].txt x1.txt"},
		{"{x[1],b}.*", "b.go src/x/y/b.tsx x[1].txt x1.txt"},
	} {
		simple, err := ExpandPattern(c.pattern)
		if err != nil {
			t.Errorf("%q: %v", c.pattern, err)
			continue
		}
		for _, p := range simple {
			if hasPathGlob(p) {
				t.Errorf("%q leaves %q, which an older FileDO does not know", c.pattern, p)
			}
		}
		for _, set := range [][]string{simple, {NormalizePattern(c.pattern)}} {
			m := NewMatcher(set)
			var byName, byMatcher []string
			for _, rel := range tree {
				dir, base := "", rel
				if i := strings.LastIndexByte(rel, '/'); i >= 0 {
					dir, base = rel[:i], rel[i+1:]
				}
				if MatchName(set, base, rel) {
					byName = append(byName, rel)
				}
				if m.Name(base) || m.WantsPath() && m.Path(dir, base) {
					byMatcher = append(byMatcher, rel)
				}
			}
			want := strings.Fields(c.want)
			if !slices.Equal(byName, want) || !slices.Equal(byMatcher, want) {
				t.Errorf("%q as %q:\nMatchName %q\nMatcher   %q\nwant      %q", c.pattern, set, byName, byMatcher, want)
			}
		}
	}
	// A filter that did not refuse the pattern still finds a name spelled with braces.
	if !MatchName([]string{"k{a,b}.txt"}, "k{a,b}.txt", "k{a,b}.txt") || !NewMatcher([]string{"k{a,b}.txt"}).Name("k{a,b}.txt") {
		t.Error("a name spelled with braces is lost")
	}
}

func TestValidatePattern(t *testing.T) {
	numbers := make([]string, 65)
	for i := range numbers {
		numbers[i] = strings.Repeat("x", i+1)
	}
	for _, p := range []string{"", " ", "./", "{a,b", "a,b}", "a{b{c,d}", "[a", "{[a,b}", "{" + strings.Join(numbers, ",") + "}",
		strings.Repeat("{a,b}", 7), strings.Repeat("{a,b}", 4000), strings.Repeat("**/a/", 9) + "b"} {
		if ValidatePattern(p) == nil {
			t.Errorf("%.40q is taken", p)
		}
	}
	for _, p := range []string{"*", "{guid}", "[{]a", "{" + strings.Join(numbers[:64], ",") + "}", strings.Repeat("{a,b}", 6),
		"src/**/{" + strings.Join(numbers[:64], ",") + "}"} {
		if err := ValidatePattern(p); err != nil {
			t.Errorf("%.40q: %v", p, err)
		}
	}
}
