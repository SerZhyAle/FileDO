package lazyre

import "testing"

func TestLazyRegexpMethods(t *testing.T) {
	re := New(`([a-z]+)=([0-9]+)`)
	if re.re != nil {
		t.Fatal("expression compiled before first use")
	}
	if !re.MatchString("a=1") {
		t.Fatal("MatchString failed")
	}
	first := re.Get()
	if first == nil || re.Get() != first {
		t.Fatal("Get did not return the same compiled regexp")
	}
	if sub := re.FindStringSubmatch("x=42"); len(sub) != 3 || sub[1] != "x" || sub[2] != "42" {
		t.Fatalf("FindStringSubmatch = %v", sub)
	}
	if got := re.ReplaceAllString("a=1 b=2", "$1:ok"); got != "a:ok b:ok" {
		t.Fatalf("ReplaceAllString = %q", got)
	}
	if all := re.FindAllStringSubmatch("a=1 b=2", -1); len(all) != 2 || all[1][1] != "b" {
		t.Fatalf("FindAllStringSubmatch = %v", all)
	}
	if idx := re.FindAllStringSubmatchIndex("a=1 b=2", -1); len(idx) != 2 || len(idx[0]) != 6 {
		t.Fatalf("FindAllStringSubmatchIndex = %v", idx)
	}
}
