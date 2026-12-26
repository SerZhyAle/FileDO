//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/statedir"
)

// FILEDO-1334: a machine answer keeps the source digits and member order.
func TestDataCLI_JSONAnswerKeepsDigitsAndOrder(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	const record = `{"z":9007199254740993,"a":"x"}`
	jsonPath := filepath.Join(dir, "a.json")
	jsonlPath := filepath.Join(dir, "a.jsonl")
	for _, p := range []string{jsonPath, jsonlPath} {
		if err := os.WriteFile(p, []byte(record+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"data", "get", jsonPath, "", "--json"}, `"value":` + record},
		{[]string{"data", "query", jsonlPath, "--json"}, `"rows":[` + record + `]`},
		{[]string{"data", "query", jsonlPath, "--columns", "z,a", "--json"}, `"rows":[` + record + `]`},
	} {
		_, raw, code := runJSONDispatch(t, c.args...)
		if code != 0 || !strings.Contains(raw, c.want) {
			t.Errorf("%v: code=%d, want %s in %s", c.args[1:], code, c.want, raw)
		}
	}
}
