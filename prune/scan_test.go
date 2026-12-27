package prune

import "testing"

func TestDatePatternsCompile(t *testing.T) {
	if reCompactDateTime.Get() == nil ||
		reDashDateTime.Get() == nil ||
		reDashDate.Get() == nil ||
		reCompactDate.Get() == nil ||
		reShortStamp.Get() == nil {
		t.Fatal("one or more date patterns failed to compile")
	}
}
