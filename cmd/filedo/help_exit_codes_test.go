package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// docCodes reads a compact code list of docs/CLI.md, such as "0-2, 10".
func docCodes(t *testing.T, cell string) []int {
	var out []int
	for _, part := range strings.Split(cell, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
		if !isRange {
			hi = lo
		}
		a, errA := strconv.Atoi(lo)
		z, errZ := strconv.Atoi(hi)
		if errA != nil || errZ != nil {
			t.Fatalf("not a code list: %q", cell)
		}
		for c := a; c <= z; c++ {
			out = append(out, c)
		}
	}
	return out
}

func TestExitCodesHelpAndReference(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../docs/CLI.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.ReplaceAll(string(raw), "\r\n", "\n")

	text, ok := renderHelpForQuery([]string{"exit-codes"})
	if !ok || len(cat.ExitCodes) == 0 || len(cat.ExitCodeNotes) == 0 {
		t.Fatal("help exit-codes has no answer")
	}
	for _, ec := range cat.ExitCodes {
		if ec.Verdict == "" || !strings.Contains(text, fmt.Sprintf("  %-3d %-12s %s", ec.Code, ec.Verdict, ec.Label)) {
			t.Errorf("help exit-codes lacks code %d", ec.Code)
		}
		if !strings.Contains(doc, fmt.Sprintf("| %d | %s | %s |", ec.Code, ec.Verdict, ec.Label)) {
			t.Errorf("docs/CLI.md exit code table lacks code %d", ec.Code)
		}
	}
	for _, note := range cat.ExitCodeNotes {
		if !strings.Contains(text, note) || !strings.Contains(doc, note) {
			t.Errorf("note missing: %s", note)
		}
	}
	data, _, ok, err := buildHelpQueryPayload([]string{"exit-codes"})
	if err != nil || !ok || data["kind"] != "exit-codes" {
		t.Fatalf("help exit-codes --json: ok=%v err=%v", ok, err)
	}

	var manifest struct {
		Families []appCmdFamily `json:"families"`
		Commands []struct {
			Name      string `json:"name"`
			Exe       string `json:"exe"`
			ExitCodes []struct {
				Code int `json:"code"`
			} `json:"exitCodes"`
		} `json:"commands"`
	}
	mraw, err := os.ReadFile("cli-commands.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(mraw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, f := range manifest.Families {
		for _, op := range f.Operations {
			// The usage cell starts with a backtick; a row of an answer table with
			// the same first cell (`devices` of `exchange devices`) names a kind there.
			_, rest, found := strings.Cut(doc, "\n| `"+op.Name+"` | `")
			if !found {
				t.Errorf("docs/CLI.md has no row for %s", op.Name)
				continue
			}
			row, _, _ := strings.Cut(rest, "\n")
			cells := strings.Split(strings.TrimSuffix(row, " |"), " | ")
			if len(op.ExitCodes) == 0 || !slices.Equal(docCodes(t, cells[len(cells)-1]), op.ExitCodes) {
				t.Errorf("%s: docs/CLI.md %q, manifest %v", op.Name, cells[len(cells)-1], op.ExitCodes)
			}
		}
	}
	for _, c := range manifest.Commands {
		exe := "filedo"
		if c.Exe != "" && c.Exe != "filedo.exe" {
			exe = c.Exe
		}
		_, rest, found := strings.Cut(doc, "\n### `"+exe+" "+c.Name+"`\n")
		if !found {
			t.Errorf("docs/CLI.md has no section for %s", c.Name)
			continue
		}
		section, _, _ := strings.Cut(rest, "\n### ")
		_, table, found := strings.Cut(section, "| Exit code | Meaning |\n| --- | --- |\n")
		var got, want []int
		for _, line := range strings.Split(table, "\n") {
			if !found || !strings.HasPrefix(line, "| ") {
				break
			}
			cell, _, _ := strings.Cut(line[2:], " |")
			got = append(got, docCodes(t, cell)...)
		}
		for _, e := range c.ExitCodes {
			want = append(want, e.Code)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: docs/CLI.md %v, manifest %v", c.Name, got, want)
		}
	}
}
