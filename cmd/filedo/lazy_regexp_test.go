package main

import (
	"testing"

	"filedo/lazyre"
)

func TestMovedMainPatternsCompile(t *testing.T) {
	cases := []struct {
		name string
		re   *lazyre.Regexp
	}{
		{"checkupWinUserPathRe", checkupWinUserPathRe},
		{"checkupUnixHomePathRe", checkupUnixHomePathRe},
		{"checkupDomainAccountRe", checkupDomainAccountRe},
		{"mcpConsoleHint", mcpConsoleHint},
		{"taskTimeSpelling", taskTimeSpelling},
	}
	for _, tc := range cases {
		if tc.re.Get() == nil {
			t.Fatalf("%s failed to compile", tc.name)
		}
	}
}
