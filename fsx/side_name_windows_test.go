package fsx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestSideNameFitsAndStaysTheSame(t *testing.T) {
	units := func(p string) int { return len(utf16.Encode([]rune(filepath.Base(p)))) }
	if got := PartialName(`C:\\d\\a.txt`); got != `C:\\d\\a.txt`+PartialSuffix {
		t.Errorf("an ordinary name: %s", got)
	}
	seen := map[string]string{}
	for _, name := range []string{
		strings.Repeat("x", 240), strings.Repeat("x", 241), strings.Repeat("x", 251) + ".txt", strings.Repeat("x", 251) + ".bin",
		strings.Repeat("\u0434", 240), strings.Repeat("\u0434", 255), strings.Repeat("\U0001F600", 127), "a" + strings.Repeat("\U0001F600", 127),
	} {
		p := `\\?\C:\d\` + name
		got := PartialName(p)
		if units(got) > 255 || !IsPartialName(got) || filepath.Dir(got) != filepath.Dir(p) || got != PartialName(p) || strings.ContainsRune(got, '\uFFFD') {
			t.Errorf("%d units -> %d: %s", units(p), units(got), got)
		}
		if whole := p + PartialSuffix; units(whole) <= 255 && got != whole {
			t.Errorf("a name that fits was changed: %s", got)
		}
		if other, ok := seen[got]; ok {
			t.Errorf("%s and %s share %s", other, p, got)
		}
		seen[got] = p
	}
}

func TestPartialFileOfALongName(t *testing.T) {
	dst := filepath.Join(t.TempDir(), strings.Repeat("n", 251)+".txt")
	p, err := CreatePartial(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.WriteString("whole"); err != nil {
		t.Fatal(err)
	}
	if err := p.Commit(time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "whole" {
		t.Fatalf("%q %v", got, err)
	}
	if left, _ := os.ReadDir(filepath.Dir(dst)); len(left) != 1 {
		t.Fatalf("left behind: %v", left)
	}
}
