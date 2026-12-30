//go:build windows

package main

import "fmt"

// The compact answer form of read-text and find-text (FILEDO-1884), asked with
// --compact. Without the flag both answers are the same as before.

// compactReadTextData drops from one read-text part the facts that are the same
// for every file or repeat another field. The line numbers stay only when the
// part is a slice of the file. "version" is intentionally preserved for guarded writes.
func compactReadTextData(d map[string]interface{}, p readTextPart) map[string]interface{} {
	for _, key := range []string{"encoding", "encodingDetected", "outputEncoding", "lineEndings",
		"mixed", "trailingNewline", "sizeBytes", "hasBroken", "selectedLines"} {
		delete(d, key)
	}
	if p.only != "lines" {
		delete(d, "lines")
	}
	if !p.truncated {
		delete(d, "truncated")
		if !p.sliced && !p.filtering {
			delete(d, "startLine")
			delete(d, "endLine")
			delete(d, "totalLines")
		}
	}
	return d
}

// findTextCompactFile is one file of a compact find-text answer. Path carries
// "!<entry>" for a hit inside an archive.
type findTextCompactFile struct {
	Path   string                 `json:"path"`
	Count  int                    `json:"count,omitempty"`
	Hits   []string               `json:"hits,omitempty"`
	Blocks []findTextCompactBlock `json:"blocks,omitempty"`
}

type findTextCompactBlock struct {
	StartLine  int      `json:"startLine"`
	EndLine    int      `json:"endLine"`
	MatchLines []int    `json:"matchLines"`
	Lines      []string `json:"lines"`
	Cut        bool     `json:"cut,omitempty"`
}

type findTextCompactResult struct {
	Pattern   string      `json:"pattern"`
	Files     interface{} `json:"files"`
	Truncated bool        `json:"truncated,omitempty"`
}

func findTextHitPath(m findTextMatch) string {
	if m.Entry != "" {
		return m.Path + "!" + m.Entry
	}
	return m.Path
}

func findTextCompactHit(m findTextMatch) string {
	text := m.Snippet
	if m.omitSnippet {
		text = m.Match
	}
	if m.Offset != nil {
		return fmt.Sprintf("@%d: %s", *m.Offset, text)
	}
	return fmt.Sprintf("%d:%d: %s", m.Line, m.Column, text)
}

// findTextCompactFiles groups one pattern's answer by file, in the order of
// a.Files: paths only with --files-only, {path, count} with --count, else hits,
// or blocks with --context.
func findTextCompactFiles(o *findTextOpts, a findTextAnswer) interface{} {
	if o.filesOnly {
		return a.Files
	}
	if o.countOnly {
		counts := []findTextFileCount{}
		if a.Counts != nil {
			counts = *a.Counts
		}
		out := make([]findTextCompactFile, len(counts))
		for i, c := range counts {
			out[i] = findTextCompactFile{Path: findTextCountPath(c), Count: c.Count}
		}
		return out
	}
	out := make([]findTextCompactFile, len(a.Files))
	index := make(map[string]int, len(a.Files))
	for i, path := range a.Files {
		out[i].Path, index[path] = path, i
	}
	if o.hasContext() {
		if a.Blocks != nil {
			for _, b := range *a.Blocks {
				if i, ok := index[b.Path]; ok {
					out[i].Blocks = append(out[i].Blocks, findTextCompactBlock{
						StartLine: b.StartLine, EndLine: b.EndLine, MatchLines: b.MatchLines, Lines: b.Lines, Cut: b.Cut,
					})
				}
			}
		}
		return out
	}
	if a.Matches != nil {
		for _, m := range *a.Matches {
			if i, ok := index[findTextHitPath(m)]; ok {
				out[i].Hits = append(out[i].Hits, findTextCompactHit(m))
			}
		}
	}
	return out
}
