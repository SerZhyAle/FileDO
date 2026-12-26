//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"

	"filedo/fsx"
)

// One edit plan for many files (FILEDO-0948):
//
//	filedo replace-text --plan <file|-> [--dry-run] [--no-undo] [--json]
//	{"files":[{"path":"a.txt","edits":[{"old":"..","new":"..","expect":1}]}]}
//
// Each file has its own edits. They go through the same all-or-nothing engine
// and the same single undo run as the rest of replace-text.

// editPlanStdin is the input stream for `--plan -`; tests swap it.
var editPlanStdin io.Reader = os.Stdin

type rawEditPlan struct {
	Files []rawEditPlanFile `json:"files"`
}

type rawEditPlanFile struct {
	Path  string            `json:"path"`
	Edits []rawEditPlanEdit `json:"edits"`
}

type rawEditPlanEdit struct {
	Old    *string         `json:"old"`
	New    *string         `json:"new"`
	Expect json.RawMessage `json:"expect"`
}

func readEditPlanBytes(source string) ([]byte, error) {
	var r io.Reader
	if source == "-" {
		if editPlanStdin == os.Stdin && term.IsTerminal(int(os.Stdin.Fd())) {
			return nil, exitClassf(10, "--plan - reads standard input, which is an interactive console; pipe the plan in or pass a file")
		}
		r = editPlanStdin
	} else {
		f, err := os.Open(source)
		if err != nil {
			return nil, preRunError(fmt.Errorf("cannot read plan file %q: %w", source, err))
		}
		defer f.Close()
		r = f
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxTextReplaceFileBytes+1))
	if err != nil {
		return nil, preRunError(fmt.Errorf("cannot read the edit plan: %w", err))
	}
	if len(raw) > maxTextReplaceFileBytes {
		return nil, exitClassf(10, "the edit plan is too large (> 64 MiB)")
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	// encoding/json turns bad bytes into U+FFFD without a word.
	if !utf8.Valid(raw) {
		return nil, exitClassf(10, "the edit plan is not valid UTF-8")
	}
	return raw, nil
}

// parseEditPlan checks the plan JSON, resolves paths, and validates edit shapes
// without inspecting the target files on disk yet, so callers can acquire
// per-file edit turns before target validation (FILEDO-1480).
func parseEditPlan(o *replaceTextOpts) (paths []string, edits [][]textPairSpec, err error) {
	raw, err := readEditPlanBytes(o.planSource)
	if err != nil {
		return nil, nil, err
	}
	var plan rawEditPlan
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&plan); err != nil {
		return nil, nil, exitClassf(10, `the edit plan is not valid JSON of the form {"files":[{"path":..,"edits":[{"old":..,"new":..}]}]}: %v`, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, nil, exitClassf(10, "the edit plan has extra data after its closing brace")
	}
	if len(plan.Files) == 0 {
		return nil, nil, exitClassf(10, "the edit plan names no files")
	}

	seen := make(map[string]struct{}, len(plan.Files))
	for fi, file := range plan.Files {
		if strings.TrimSpace(file.Path) == "" {
			return nil, nil, exitClassf(10, "files[%d]: missing \"path\"", fi)
		}
		if strings.ContainsAny(strings.TrimPrefix(file.Path, `\\?\`), "*?") {
			return nil, nil, exitClassf(10, "files[%d]: path %q cannot contain wildcard characters", fi, file.Path)
		}
		abs, aerr := fsx.Abs(file.Path)
		if aerr != nil {
			return nil, nil, exitClassf(10, "files[%d]: cannot resolve path %q: %v", fi, file.Path, aerr)
		}
		abs = trimTrailingSeparators(abs)
		key := editTurnKey(abs)
		if _, dup := seen[key]; dup {
			return nil, nil, exitClassf(10, "files[%d]: %q is listed twice; put all its edits in one entry", fi, abs)
		}
		seen[key] = struct{}{}

		if len(file.Edits) == 0 {
			return nil, nil, exitClassf(10, "files[%d]: %q has no edits", fi, abs)
		}
		specs := make([]textPairSpec, 0, len(file.Edits))
		for ei, e := range file.Edits {
			switch {
			case e.Old == nil || *e.Old == "":
				return nil, nil, exitClassf(10, "files[%d].edits[%d]: \"old\" is missing or empty", fi, ei)
			case e.New == nil:
				return nil, nil, exitClassf(10, "files[%d].edits[%d]: missing \"new\"", fi, ei)
			}
			expect, eerr := parseJSONExpect(e.Expect, o.expect)
			if eerr != nil {
				return nil, nil, exitClassf(10, "files[%d].edits[%d]: %v", fi, ei, eerr)
			}
			specs = append(specs, textPairSpec{Mode: textModeLiteral, Old: *e.Old, New: *e.New, Expect: expect})
		}
		paths = append(paths, abs)
		edits = append(edits, specs)
	}
	return paths, edits, nil
}

// loadEditPlan checks the whole plan and every path it names, and returns the
// files with the edits of each one at the same index. Nothing is written.
func loadEditPlan(o *replaceTextOpts) (paths []string, edits [][]textPairSpec, err error) {
	paths, edits, err = parseEditPlan(o)
	if err != nil {
		return nil, nil, err
	}
	if verr := validateReplaceTextPaths(paths); verr != nil {
		return nil, nil, verr
	}
	return paths, edits, nil
}

// editAlreadyThere reports that text already holds the result of the edit.
// An edit that only removes text (old contains new) is never taken as done:
// its new text is found in the untouched file too.
func editAlreadyThere(text string, pair textPairSpec, oldMatches []textMatch) bool {
	if pair.New == "" {
		return false
	}
	newMatches := findExactMatches(text, pair.New)
	if len(newMatches) == 0 || !pair.Expect.Matches(len(newMatches)) {
		return false
	}
	canonOld, _ := canonicalizeEOLWithMap(pair.Old)
	canonNew, _ := canonicalizeEOLWithMap(pair.New)
	if !strings.Contains(canonNew, canonOld) {
		return len(oldMatches) == 0 && !strings.Contains(canonOld, canonNew)
	}
	// The new text holds the old one: every old match must sit inside a new one.
	n := 0
	for _, m := range oldMatches {
		for n < len(newMatches) && newMatches[n].OrigEnd < m.OrigEnd {
			n++
		}
		if n == len(newMatches) || m.OrigStart < newMatches[n].OrigStart {
			return false
		}
	}
	return true
}

// textNearPlace is the part of a file most like an old text that did not match.
type textNearPlace struct {
	Line       int      `json:"line"`
	Similarity int      `json:"similarityPercent"`
	Text       []string `json:"text"`
	DiffersAt  int      `json:"differsAtLine,omitempty"`
	Expected   string   `json:"expected,omitempty"`
	Found      string   `json:"found,omitempty"`
}

const (
	nearMinScore     = 0.35
	nearMaxCompares  = 4_000_000
	nearMaxShowLines = 8
	nearMaxShowRunes = 200
)

func lineBigrams(line string) []uint64 {
	r := []rune(strings.TrimSpace(line))
	if len(r) == 1 {
		return []uint64{uint64(r[0])}
	}
	out := make([]uint64, 0, len(r))
	for i := 0; i+1 < len(r); i++ {
		out = append(out, uint64(r[i])<<32|uint64(r[i+1]))
	}
	slices.Sort(out)
	return out
}

// lineLikeness is 1 for equal lines and less the further apart they are. It
// leans on how much of the wanted line is present, so a fragment finds its line.
func lineLikeness(want, have string, wantGrams, haveGrams []uint64) float64 {
	if want == have {
		return 1
	}
	if strings.TrimSpace(want) == strings.TrimSpace(have) {
		return 0.95
	}
	if len(wantGrams) == 0 || len(haveGrams) == 0 {
		return 0
	}
	common := 0
	for i, j := 0, 0; i < len(wantGrams) && j < len(haveGrams); {
		switch {
		case wantGrams[i] < haveGrams[j]:
			i++
		case wantGrams[i] > haveGrams[j]:
			j++
		default:
			common, i, j = common+1, i+1, j+1
		}
	}
	contained := float64(common) / float64(len(wantGrams))
	dice := 2 * float64(common) / float64(len(wantGrams)+len(haveGrams))
	return 0.9 * (0.7*contained + 0.3*dice)
}

func clipNearLine(s string) string {
	r := []rune(s)
	if len(r) <= nearMaxShowRunes {
		return s
	}
	return string(r[:nearMaxShowRunes]) + ".."
}

// nearestPlace returns the closest place to oldText, or nil when nothing in the
// file is like it. Long inputs are scored on their first lines only.
func nearestPlace(text, oldText string) *textNearPlace {
	fileLines := splitDisplayLines(text)
	oldLines := splitDisplayLines(oldText)
	if len(fileLines) == 0 || len(oldLines) == 0 {
		return nil
	}
	scored := max(1, min(len(oldLines), nearMaxCompares/len(fileLines)))
	oldGrams := make([][]uint64, scored)
	total := 0
	for i := range oldGrams {
		oldGrams[i] = lineBigrams(oldLines[i])
		total += len(oldGrams[i]) + 1
	}
	fileGrams := make([][]uint64, len(fileLines))
	grams := func(i int) []uint64 {
		if fileGrams[i] == nil {
			fileGrams[i] = lineBigrams(fileLines[i])
		}
		return fileGrams[i]
	}

	best, bestScore := -1, 0.0
	for start := 0; start <= max(0, len(fileLines)-len(oldLines)); start++ {
		if runStopRequested() {
			return nil
		}
		sum := 0.0
		for i := 0; i < scored && start+i < len(fileLines); i++ {
			sum += float64(len(oldGrams[i])+1) * lineLikeness(oldLines[i], fileLines[start+i], oldGrams[i], grams(start+i))
		}
		if score := sum / float64(total); score > bestScore {
			best, bestScore = start, score
		}
	}
	if best < 0 || bestScore < nearMinScore {
		return nil
	}

	near := &textNearPlace{Line: best + 1, Similarity: int(bestScore * 100)}
	for i := 0; i < len(oldLines); i++ {
		have := ""
		if best+i < len(fileLines) {
			have = fileLines[best+i]
		}
		// The first and last line of the old text may be parts of longer lines.
		if oldLines[i] != have {
			near.DiffersAt = best + i + 1
			near.Expected, near.Found = clipNearLine(oldLines[i]), clipNearLine(have)
			break
		}
	}
	// Show the window from a few lines before the difference.
	from := best
	if near.DiffersAt > 0 {
		from = max(best, near.DiffersAt-1-nearMaxShowLines/2)
	}
	for i := from; i < len(fileLines) && i < best+len(oldLines) && len(near.Text) < nearMaxShowLines; i++ {
		near.Text = append(near.Text, clipNearLine(fileLines[i]))
	}
	return near
}

func printNearPlace(n *textNearPlace) {
	fmt.Printf("    closest place: line %d (%d%% alike)\n", n.Line, n.Similarity)
	if n.DiffersAt > 0 {
		fmt.Printf("    first difference at line %d\n      expected: %s\n      found:    %s\n", n.DiffersAt, n.Expected, n.Found)
	}
}
