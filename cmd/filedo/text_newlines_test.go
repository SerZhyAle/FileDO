//go:build windows

package main

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/statedir"
)

// FILEDO-0524: a replacement keeps the bytes of every line it does not change,
// also where the matched text mixes line endings.

func replaceInTemp(t *testing.T, orig, oldText, newText string, extra ...string) (got string, raw string, code int) {
	t.Helper()
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	oldFile := filepath.Join(dir, "old.txt")
	newFile := filepath.Join(dir, "new.txt")
	for path, text := range map[string]string{target: orig, oldFile: oldText, newFile: newText} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	args := append([]string{"replace-text", target, "--old-file", oldFile, "--new-file", newFile, "--json"}, extra...)
	_, raw, code = runJSONDispatch(t, args...)
	out, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), raw, code
}

const mixedSample = "alpha\r\nbravo\ncharlie\r\ndelta\necho\n"

func TestNewlines_ReplaceKeepsUntouchedEndings(t *testing.T) {
	cases := []struct {
		name, orig, old, new, want string
		extra                      []string
	}{
		{
			name: "LF request against a mixed span",
			orig: mixedSample,
			old:  "bravo\ncharlie\ndelta",
			new:  "bravo\nCHARLIE\ndelta",
			want: "alpha\r\nbravo\nCHARLIE\r\ndelta\necho\n",
		},
		{
			name: "whole file, byte-faithful: the new file is written byte for byte",
			orig: mixedSample,
			old:  mixedSample,
			new:  "alpha\r\nbravo\nNEW\r\ncharlie\r\ndelta\necho\n",
			want: "alpha\r\nbravo\nNEW\r\ncharlie\r\ndelta\necho\n",
		},
		{
			name: "whole file, new saved with LF only",
			orig: mixedSample,
			old:  mixedSample,
			new:  "alpha\nbravo\nNEW\ncharlie\ndelta\necho\nlast\n",
			want: "alpha\r\nbravo\nNEW\ncharlie\r\ndelta\necho\nlast\n",
		},
		{
			name: "two edits and a deletion",
			orig: "a\r\nb\nc\r\nd\ne\r\nf\n",
			old:  "a\nb\nc\nd\ne\nf\n",
			new:  "a\nB\nc\ne\nX\nf\n",
			want: "a\r\nB\nc\r\ne\r\nX\r\nf\n",
		},
		{
			name:  "regex across mixed endings",
			orig:  mixedSample,
			old:   "bravo\\n(charlie)\\ndelta",
			new:   "bravo\n[$1]\nextra\ndelta",
			want:  "alpha\r\nbravo\n[charlie]\r\nextra\r\ndelta\necho\n",
			extra: []string{"--regex"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, raw, code := replaceInTemp(t, c.orig, c.old, c.new, c.extra...)
			if code != 0 {
				t.Fatalf("code=%d raw=%s", code, raw)
			}
			if got != c.want {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestNewlines_TooManyChangedLinesRefusesAndWritesNothing(t *testing.T) {
	var oldText, newText strings.Builder
	for i := range maxPairedLineEdits {
		eol := "\n"
		if i%2 == 0 {
			eol = "\r\n"
		}
		fmt.Fprintf(&oldText, "old %d%s", i, eol)
		fmt.Fprintf(&newText, "new %d%s", i, eol)
	}
	got, raw, code := replaceInTemp(t, oldText.String(), oldText.String(), newText.String())
	if code != 10 || !strings.Contains(raw, reasonLineEndingsRefused) {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	if got != oldText.String() {
		t.Fatal("a refused file was written")
	}
}

// The pairing must be a longest common subsequence: a shorter one would give an
// unchanged line another line's ending.
func TestNewlines_PairingIsMaximal(t *testing.T) {
	rng := rand.New(rand.NewSource(524))
	random := func() []textLine {
		lines := make([]textLine, rng.Intn(12))
		for i := range lines {
			lines[i] = textLine{Body: string(rune('a' + rng.Intn(3))), EOL: "\n"}
		}
		return lines
	}
	for range 3000 {
		a, b := random(), random()
		kept, ok := pairUnchangedLines(a, b, len(a)+len(b))
		if !ok {
			t.Fatalf("not paired: %v %v", a, b)
		}
		paired, last := 0, -1
		for i, o := range kept {
			if o < 0 {
				continue
			}
			if o <= last || a[o].Body != b[i].Body {
				t.Fatalf("bad pair %v of %v %v", kept, a, b)
			}
			paired, last = paired+1, o
		}
		lcs := make([][]int, len(a)+1)
		for i := range lcs {
			lcs[i] = make([]int, len(b)+1)
		}
		for i := len(a) - 1; i >= 0; i-- {
			for j := len(b) - 1; j >= 0; j-- {
				if a[i].Body == b[j].Body {
					lcs[i][j] = lcs[i+1][j+1] + 1
				} else {
					lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
				}
			}
		}
		if paired != lcs[0][0] {
			t.Fatalf("paired %d, longest %d: %v %v", paired, lcs[0][0], a, b)
		}
	}
}
