//go:build windows

package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"filedo/inspectrule"
	"filedo/sizehist"
	"filedo/statedir"
)

// What has grown since the last look (FILEDO-0954). "filedo sizes" keeps the
// folder sizes it found and, when an earlier look at the same folder exists,
// says what changed. nohist keeps nothing and still compares. Nothing runs
// between two looks and nothing is deleted from here.

const (
	sizesChangesShown  = 10 // rows of each list, unless --limit asks otherwise
	sizesSkippedNamed  = 5  // folders named on the console as not compared
	sizesLookTimeShown = "2006-01-02 15:04"

	// sizesBeforeEnv is set by the FileDO window when it opens over a finished
	// run: the moment that run started (RFC 3339). If a look was kept since
	// then, this run compares with the one before it and keeps nothing -
	// otherwise it would compare the run with itself and show no growth.
	sizesBeforeEnv = "FILEDO_SIZES_BEFORE"
)

// sizesHistory is what is known about a root before it is measured.
type sizesHistory struct {
	dir  string // "" when there is nowhere to keep looks
	prev *sizehist.Look
	keep bool
	kept time.Time // the look of the run named by sizesBeforeEnv, if it kept one
}

func openSizesHistory(absRoot string, keep bool) sizesHistory {
	state, err := statedir.Dir()
	if err != nil {
		return sizesHistory{}
	}
	h := sizesHistory{dir: sizehist.Dir(state, absRoot, volumeSerialOf(absRoot)), keep: keep}
	if h.prev, err = sizehist.Latest(h.dir); err != nil {
		fmt.Printf("Note: earlier looks could not be read: %v\n", err)
		h.prev = nil
	}
	before, perr := time.Parse(time.RFC3339Nano, os.Getenv(sizesBeforeEnv))
	if perr != nil || h.prev == nil || h.prev.TakenAt.Before(before) {
		return h
	}
	h.keep, h.kept = false, h.prev.TakenAt
	if h.prev, err = sizehist.LatestBefore(h.dir, before); err != nil {
		fmt.Printf("Note: earlier looks could not be read: %v\n", err)
		h.prev = nil
	}
	return h
}

// depth is how deep to measure when asked levels are to be shown.
func (h sizesHistory) depth(asked int) int {
	if h.dir == "" || (!h.keep && h.prev == nil) {
		return asked
	}
	return max(asked, sizehist.Depth)
}

// volumeSerialOf tells apart two volumes that take the same letter or name.
func volumeSerialOf(path string) string {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	buf := make([]uint16, 32768)
	if err := windows.GetVolumePathName(p, &buf[0], uint32(len(buf))); err != nil {
		return ""
	}
	var serial uint32
	if err := windows.GetVolumeInformation(&buf[0], nil, 0, &serial, nil, nil, nil, 0); err != nil {
		return ""
	}
	return fmt.Sprintf("%08x", serial)
}

// sizesGrowth is the comparison of one run: diff is nil on the first look.
type sizesGrowth struct {
	diff   *sizehist.Diff
	keptAt time.Time // zero when this look was not kept
}

// settle compares what was measured with the look before and keeps it. It is
// nil when there is nothing to say: no earlier look and none kept.
func (h sizesHistory) settle(absRoot string, depth int, res *sizesResult) *sizesGrowth {
	if h.dir == "" || (!h.keep && h.prev == nil && h.kept.IsZero()) {
		return nil
	}
	cur := &sizehist.Look{
		Root:      absRoot,
		TakenAt:   time.Now(),
		Depth:     depth,
		Total:     res.total.bytes,
		RootFiles: res.rootBytes,
		Folders:   make([]sizehist.Folder, 0, len(res.folders)),
	}
	for _, f := range res.folders {
		cur.Folders = append(cur.Folders, sizehist.Folder{Path: f.Path, Size: f.SizeBytes, Incomplete: f.Incomplete})
	}
	for _, u := range res.unreadable {
		if u.path == absRoot {
			// Nothing was measured: kept, it would stand in the way of the
			// last look that was.
			return nil
		}
		cur.Blind = append(cur.Blind, sizehist.NewBlind(slashRel(u.path), depth))
	}

	g := &sizesGrowth{keptAt: h.kept}
	if h.prev != nil {
		g.diff = sizehist.Compare(h.prev, cur)
	}
	if h.keep {
		if err := sizehist.Save(h.dir, cur); err != nil {
			fmt.Printf("Note: this look could not be kept: %v\n", err)
		} else {
			g.keptAt = cur.TakenAt
		}
	}
	if g.diff == nil && g.keptAt.IsZero() {
		return nil
	}
	return g
}

// sizesRow is a folder of the answer with what it was at the look before.
type sizesRow struct {
	inspectrule.FolderRow
	Change        string `json:"change,omitempty"`
	PreviousBytes *int64 `json:"previousBytes,omitempty"`
	ChangeBytes   *int64 `json:"changeBytes,omitempty"`
}

func (g *sizesGrowth) rows(folders []sizeFolderEntry) []sizesRow {
	rows := make([]sizesRow, len(folders))
	for i, f := range folders {
		rows[i].FolderRow = f
		if g == nil || g.diff == nil {
			continue
		}
		c, ok := g.diff.Folders[strings.ToLower(f.Path)]
		if !ok {
			continue // deeper than the look before
		}
		rows[i].Change = c.Kind
		if c.Kind != sizehist.Unreadable {
			before, delta := c.Before, c.Delta()
			rows[i].PreviousBytes, rows[i].ChangeBytes = &before, &delta
		}
	}
	return rows
}

type sizesChangeRow struct {
	Path          string `json:"path"`
	Change        string `json:"change"`
	SizeBytes     int64  `json:"sizeBytes"`
	PreviousBytes int64  `json:"previousBytes"`
	ChangeBytes   int64  `json:"changeBytes"`
	Incomplete    bool   `json:"incomplete,omitempty"`
	AtLeast       bool   `json:"atLeast,omitempty"`
}

func sizesChangeRows(changes []sizehist.Change, limit int) []sizesChangeRow {
	rows := []sizesChangeRow{}
	for _, c := range changes[:min(limit, len(changes))] {
		rows = append(rows, sizesChangeRow{Path: c.Path, Change: c.Kind, SizeBytes: c.Now,
			PreviousBytes: c.Before, ChangeBytes: c.Delta(), Incomplete: c.Incomplete, AtLeast: c.AtLeast})
	}
	return rows
}

func sizesSigned(c sizehist.Change) string {
	s, delta := "+", c.Delta()
	if delta < 0 {
		s, delta = "-", -delta
	}
	s += formatBytesShortInt64(delta)
	if c.AtLeast {
		s = "at least " + s
	}
	return s
}

// answer adds the comparison to the data of the run; it has to be there before
// the data is handed over.
func (g *sizesGrowth) answer(limit int, data map[string]interface{}) {
	if g == nil {
		return
	}
	if g.diff == nil {
		data["growth"] = map[string]interface{}{"available": false, "keptAt": g.keptAt.Format(time.RFC3339)}
		return
	}
	if limit <= 0 {
		limit = sizesChangesShown
	}
	d := g.diff
	grew, shrank, skipped := d.Grew(), d.Shrank(), d.NotCompared()
	growth := map[string]interface{}{
		"available":     true,
		"since":         d.Since.Format(time.RFC3339),
		"comparedDepth": d.Depth,
		"grown":         sizesChangeRows(grew, limit),
		"shrunk":        sizesChangeRows(shrank, limit),
		"grownCount":    len(grew),
		"shrunkCount":   len(shrank),
		"notCompared":   append([]string{}, skipped...),
		"totalChange":   d.Total.Kind,
	}
	if d.Total.Kind != sizehist.Unreadable {
		growth["totalChangeBytes"] = d.Total.Delta()
	}
	data["growth"] = growth
}

// print writes the comparison to the console.
func (g *sizesGrowth) print(limit int) {
	if g == nil {
		return
	}
	if g.diff == nil {
		fmt.Printf("\nNothing to compare with yet: this is the first look kept for this folder.\n"+
			"The next look will show what changed since %s.\n", g.keptAt.Local().Format(sizesLookTimeShown))
		return
	}
	if limit <= 0 {
		limit = sizesChangesShown
	}
	d := g.diff
	grew, shrank, skipped := d.Grew(), d.Shrank(), d.NotCompared()

	fmt.Printf("\nChanged since %s:\n", d.Since.Local().Format(sizesLookTimeShown))
	list := func(title string, changes []sizehist.Change) {
		if len(changes) == 0 {
			return
		}
		fmt.Printf("  %s:\n", title)
		for _, c := range changes[:min(limit, len(changes))] {
			name := c.Path
			if name == sizehist.RootFilesPath {
				name = "(files in root)"
			}
			if c.Kind == sizehist.New || c.Kind == sizehist.Removed {
				name += " [" + c.Kind + "]"
			}
			if c.Incomplete {
				name += " [incomplete]"
			}
			fmt.Printf("    %12s  %s\n", sizesSigned(c), name)
		}
		if len(changes) > limit {
			fmt.Printf("    .. and %d more\n", len(changes)-limit)
		}
	}
	list("Grew", grew)
	list("Shrank", shrank)
	if len(skipped) > 0 {
		fmt.Printf("  Not compared, read differently this time: %d folder(s)\n", len(skipped))
		for _, p := range skipped[:min(sizesSkippedNamed, len(skipped))] {
			fmt.Printf("    %s\n", p)
		}
	}
	switch {
	case d.Total.Kind == sizehist.Unreadable:
		fmt.Println("  Whole folder: not compared, read differently this time")
	case d.Total.Delta() != 0:
		fmt.Printf("  Whole folder: %s\n", sizesSigned(d.Total))
	case len(grew) == 0 && len(shrank) == 0 && len(skipped) == 0:
		fmt.Println("  Nothing changed.")
	}
}
