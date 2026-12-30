//go:build windows

package main

import (
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"unicode"
)

// The short way of find-text (FILEDO-1977) must answer what the present way answers.

func findShortCorpus() map[string]string {
	lf := strings.Join([]string{
		"func openWindows(ctx context.Context) error {",
		"	copyAll(ctx); moveOne(ctx) // delete_it(ctx",
		"FUNC CloseWINDOWS(x) {}",
		"Привет мир, это строка с func яблокоWindows( внутри",
		"naïve café: Kelvin and word123 Item4567 Ab1234",
		"",
		"   indented TODO: fixme",
		"end of line needle",
		"needle needleneedle NEEDLE",
		"x = a.b(c)[d]{2} + 5 ^ $HOME \\path",
		"ёWord999 Word999ё éAbc123",
		"tab\there\vvt and nbsp\u00a0here",
		"last line without end: needle",
	}, "\n")
	mixed := strings.Replace(strings.Replace(lf, "\n", "\r\n", 3), "\n", "\r", 2)
	return map[string]string{
		"lf":           lf,
		"crlf":         strings.ReplaceAll(lf, "\n", "\r\n") + "\r\n",
		"cr":           strings.ReplaceAll(lf, "\n", "\r"),
		"mixed":        mixed,
		"odd ends":     "needle\r\r\nneedle\n\rneedle\r",
		"empty":        "",
		"no match":     "nothing\n",
		"strangers":    "\u0130tem \u212aelvin \u0130TEM kelvin\nitem kit\n",
		"replacement":  "a\ufffdneedle\n",
		"only newline": "\n\n\n",
		"large":        strings.Repeat(lf+"\n"+mixed+"\r\n", 1+2*findPieceBytes/len(lf+mixed)),
	}
}

var findShortRegexes = []struct {
	pattern string
	planned bool
}{
	{`func \w+Windows\(`, true},
	{`(copy|move|delete)\w*\(ctx`, true},
	{`\b[A-Z][a-z]+[0-9]{3,}\b`, true},
	{`needle`, true},
	{`^needle`, true},
	{`needle$`, true},
	{`^\t+\w+`, true},
	{`needle|fixme|TODO`, true},
	{`n(ee)+dle`, true},
	{`ne{2}dle`, true},
	{`ne{1,}?dle`, true},
	{`ne.dle`, true},
	{`\bword\d+\b`, true},
	{`Word\d{3}\b`, true},
	{`\w+`, true},
	{`\d+`, true},
	{`[a-z]+\.[a-z]\(`, true},
	{`[^\n]+needle`, true},
	{`[^"\s]+\(ctx`, true},
	{`\S+Windows`, true},
	{`(?:open|Close)WINDOWS`, true},
	{`(?<verb>copy|move)All`, true},
	{`a\.b\(c\)\[d\]\{2} \+ 5 \^ \$HOME \\path`, true},
	{`[а-я]+Windows`, true},
	{`яблоко\w+`, true},
	{`é\w+`, true},
	{`tab\there`, true},
	{`K\w+ and`, true},
	{`[Kk]elvin`, true},
	{`i?tem`, true},
	{`(a*)*needle`, true},
	{`x?needle`, true},
	// The present way: a line end may be inside, or something outside the line matters.
	{`func\s+\w+`, false},
	{`[^"]+needle`, false},
	{`\W+needle`, false},
	{`(?<=func )\w+`, false},
	{`needle(?=\r)`, false},
	{`(\w)\1`, false},
	{`(?s)needle.`, false},
	{`(?i)needle`, false},
	{`needle\n`, false},
	{`\Aneedle`, false},
	{`needle\z`, false},
	{`[\t-~]+x`, false},
	{`x*`, false},
	{`^`, false},
}

func TestFindTextShortRegexEqualsPresent(t *testing.T) {
	stop := func() bool { return false }
	corpus := findShortCorpus()
	for _, ignoreCase := range []bool{false, true} {
		for _, multiline := range []bool{false, true} {
			for _, c := range findShortRegexes {
				plan := planFindTextRegex(c.pattern, ignoreCase, multiline)
				want := c.planned && !(multiline && c.pattern == `ne.dle`) &&
					!(ignoreCase && (c.pattern == `яблоко\w+` || c.pattern == `é\w+`)) // no ASCII literal
				if (plan != nil) != want {
					t.Errorf("%q i=%v m=%v: planned %v", c.pattern, ignoreCase, multiline, plan != nil)
					continue
				}
				if plan == nil {
					continue
				}
				o := &findTextOpts{regex: true, ignoreCase: ignoreCase, multiline: multiline, patterns: []string{c.pattern}, excludeLines: []string{"TODO"}}
				if err := o.compileExcludeLines(); err != nil {
					t.Fatal(err)
				}
				res, err := compileFindTextRegexes(o)
				if err != nil {
					t.Fatal(err)
				}
				for name, text := range corpus {
					if name == "large" && (multiline || !strings.Contains(c.pattern, `\b`) && c.pattern != `needle`) {
						continue
					}
					for _, lim := range []struct {
						filesOnly bool
						remain    int
					}{{false, -1}, {false, 3}, {true, -1}} {
						got, ok, gerr := plan.regexMatches("p", "r", "utf-8", text, res[0], lim.filesOnly, lim.remain, stop, o)
						if !ok {
							continue
						}
						exp, _, _, eerr := findRegexMatchesInText("p", "r", "utf-8", text, res[0], lim.filesOnly, lim.remain, stop, o)
						if gerr != nil || eerr != nil {
							t.Fatalf("%q %s: %v / %v", c.pattern, name, gerr, eerr)
						}
						if !sameFindHits(got, exp) {
							t.Fatalf("%q i=%v m=%v %s %+v: short %d present %d\n%s", c.pattern, ignoreCase, multiline, name, lim, len(got), len(exp), firstFindDiff(got, exp))
						}
					}
				}
			}
		}
	}
}

func sameFindHits(a, b []findTextMatch) bool {
	return len(a) == 0 && len(b) == 0 || reflect.DeepEqual(a, b)
}

func firstFindDiff(a, b []findTextMatch) string {
	for i := range min(len(a), len(b)) {
		if !reflect.DeepEqual(a[i], b[i]) {
			x, _ := a[i].MarshalJSON()
			y, _ := b[i].MarshalJSON()
			return "short " + string(x) + "\npresent " + string(y)
		}
	}
	return "one is longer"
}

func TestFindTextShortLiteralEqualsPresent(t *testing.T) {
	stop := func() bool { return false }
	patterns := []string{"needle", "NeedLe", "e", "needleneedle", "func ", "Windows(", "ctx", "Привет", "ё", "\t", "tem", "kelvin", "a\ufffd", " ", "\v"}
	for _, ignoreCase := range []bool{false, true} {
		for _, p := range patterns {
			plan := planFindTextLiteral(p, ignoreCase)
			if (plan == nil) != (ignoreCase && !isASCIIText(strings.ToLower(p))) {
				t.Fatalf("%q i=%v: planned %v", p, ignoreCase, plan != nil)
			}
			if plan == nil {
				continue
			}
			o := &findTextOpts{ignoreCase: ignoreCase, excludeLines: []string{"TODO"}}
			for name, text := range findShortCorpus() {
				for _, lim := range []struct {
					filesOnly bool
					remain    int
				}{{false, -1}, {false, 3}, {true, -1}} {
					got, ok := plan.literalMatches("p", "r", "utf-8", text, lim.filesOnly, lim.remain, stop, o)
					if !ok {
						continue
					}
					exp, _, _ := findLiteralMatchesInText("p", "r", "utf-8", text, p, ignoreCase, lim.filesOnly, lim.remain, stop, o)
					if !sameFindHits(got, exp) {
						t.Fatalf("%q i=%v %s %+v: %s", p, ignoreCase, name, lim, firstFindDiff(got, exp))
					}
				}
			}
		}
	}
}

func TestFindTextShortParts(t *testing.T) {
	// Only U+0130 and U+212A lower into ASCII.
	for r := rune(0x80); r <= unicode.MaxRune; r++ {
		if l := unicode.ToLower(r); l < 0x80 && !(r == 0x130 && l == 'i' || r == 0x212a && l == 'k') {
			t.Fatalf("%U lowers to %q", r, l)
		}
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for n := range 200 {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(rng.IntN(256))
		}
		got := make([]byte, n)
		lowerASCIIInto(got, string(b))
		if string(got) != lowerASCII(b) {
			t.Fatalf("lower %x: %x", b, got)
		}
	}
	for n := range 2000 {
		var sb strings.Builder
		for range n % 40 {
			sb.WriteString([]string{"a", "\r", "\n", "\r\n", "ё"}[rng.IntN(5)])
		}
		s := sb.String()
		canon, origByteOff := canonicalizeEOLWithMap(s)
		if canonicalEOL(s) != canon {
			t.Fatalf("canonical %q", s)
		}
		cur := findEOLCursor{s: s}
		for off := range len(canon) + 1 {
			if got := cur.orig(off); got != origByteOff[off] {
				t.Fatalf("%q at %d: %d, not %d", s, off, got, origByteOff[off])
			}
		}
	}
	for _, raw := range [][]byte{[]byte("abc ё\r\n"), []byte("\xef\xbb\xbfabc"), {}, []byte("\xef\xbb\xbf"), []byte("a\x00b")} {
		for _, enc := range []string{"", "utf8"} {
			got, ok := findTextPlainUTF8(raw, enc)
			exp, e, _, _, err := decodeReadTextBytes("a.txt", raw, enc)
			if !ok || err != nil || e.Name != "utf-8" || got != exp {
				t.Fatalf("%q %q: %q %v, present %q %q %v", raw, enc, got, ok, exp, e.Name, err)
			}
		}
	}
	for _, raw := range [][]byte{{0xff, 0xfe, 'a', 0}, {0xc0, 'a'}} {
		if _, ok := findTextPlainUTF8(raw, ""); ok {
			t.Fatalf("%x taken as plain", raw)
		}
	}
	if _, ok := findTextPlainUTF8([]byte("a"), "cp1251"); ok {
		t.Fatal("a forced code page taken as plain")
	}
}
