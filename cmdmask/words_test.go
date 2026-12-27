package cmdmask

import "testing"

func TestWordPatternsCompile(t *testing.T) {
	if optionRe.Get() == nil || shortRe.Get() == nil {
		t.Fatal("word pattern failed to compile")
	}
}
