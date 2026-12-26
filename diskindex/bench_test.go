package diskindex

import (
	"fmt"
	"runtime"
	"testing"
)

// BenchmarkMemory builds the index of a volume as large as the probe's (1.6
// million folders, 6 million files) and reports the heap it takes. Optional:
// go test ./diskindex/ -run ^$ -bench Memory -benchtime 1x
func BenchmarkMemory(b *testing.B) {
	const (
		folders   = 1_600_000
		files     = 6_000_000
		perFolder = 8
	)
	heap := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	for b.Loop() {
		base := heap()
		ix := New(id(0))
		entries := make([]Entry, 0, perFolder)
		next := 1
		for n := 0; next < folders; n++ {
			entries = entries[:0]
			for ; len(entries) < perFolder && next < folders; next++ {
				entries = append(entries, Entry{Name: fmt.Sprintf("folder-%07d", next), ID: id(next), Attributes: aDir})
			}
			if _, err := ix.Replace(id(n), 1, entries); err != nil {
				b.Fatal(err)
			}
		}
		withFolders := heap()
		names := make([]string, perFolder)
		for i := range names {
			names[i] = fmt.Sprintf("file-name-%02d.data", i)
		}
		done := 0
		for n := 0; n < folders; n++ {
			count := (files - done) / (folders - n)
			// A second listing keeps the subfolders and adds the files.
			entries = entries[:0]
			for c := ix.recs[n].firstChild; c != none; c = ix.recs[c].nextSibling {
				s := &ix.recs[c]
				entries = append(entries, Entry{Name: s.name, ID: s.id, Attributes: aDir})
			}
			for i := range count {
				entries = append(entries, Entry{Name: names[i], Attributes: aFile, Size: 1})
			}
			if _, err := ix.Replace(id(n), 1, entries); err != nil {
				b.Fatal(err)
			}
			done += count
		}
		all := heap()
		b.ReportMetric(float64(withFolders-base)/folders, "B/folder")
		b.ReportMetric(float64(all-withFolders)/files, "B/file")
		b.ReportMetric(float64(all-base)/(1<<20), "MB-total")
		runtime.KeepAlive(ix)
	}
}

// BenchmarkList times a name search over an index as large as a full developer
// drive (2.4 million files). Optional:
// go test ./diskindex/ -run ^$ -bench List -benchtime 3x
func BenchmarkList(b *testing.B) {
	const (
		folders = 300_000
		subs    = 8
		files   = 8
	)
	ix := New(id(0))
	entries := make([]Entry, 0, subs+files)
	next := 1
	for n := 0; n < folders; n++ {
		entries = entries[:0]
		for i := 0; i < subs && next < folders; i, next = i+1, next+1 {
			entries = append(entries, Entry{Name: fmt.Sprintf("Folder-%07d", next), ID: id(next), Attributes: aDir})
		}
		for i := range files {
			ext := "Data"
			if (n*files+i)%22 == 0 {
				ext = "go"
			}
			entries = append(entries, Entry{Name: fmt.Sprintf("Some_File-Name-%07d.%s", n*files+i, ext), Attributes: aFile, Size: 1})
		}
		if _, err := ix.Replace(id(n), 1, entries); err != nil {
			b.Fatal(err)
		}
	}
	for _, pattern := range []string{"no-such-name-*", "*.go"} {
		b.Run(pattern, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				a, err := ix.List(id(0), ListQuery{Names: []string{pattern}, Kind: "file", SortBy: "name"}, nil)
				if err != nil {
					b.Fatal(err)
				}
				b.ReportMetric(float64(a.MatchedCount), "matches")
			}
		})
	}
}

// BenchmarkListVariedModTime times a ~100k-match listing where every file has a
// distinct modification timestamp and mixed-case path. Optional:
// go test ./diskindex/ -run ^$ -bench ListVariedModTime -benchtime 3x -benchmem
func BenchmarkListVariedModTime(b *testing.B) {
	const (
		folders = 20_000
		subs    = 8
		files   = 5
	)
	ix := New(id(0))
	entries := make([]Entry, 0, subs+files)
	next := 1
	const baseSec int64 = 1_700_000_000
	for n := 0; n < folders; n++ {
		entries = entries[:0]
		for i := 0; i < subs && next < folders; i, next = i+1, next+1 {
			entries = append(entries, Entry{Name: fmt.Sprintf("Folder-%07d", next), ID: id(next), Attributes: aDir})
		}
		for i := range files {
			seq := int64(n*files + i)
			entries = append(entries, Entry{
				Name:       fmt.Sprintf("Some_File-Name-%07d.go", seq),
				Attributes: aFile,
				Size:       seq + 1,
				ModTime:    (baseSec + seq) * 1e9,
			})
		}
		if _, err := ix.Replace(id(n), 1, entries); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		a, err := ix.List(id(0), ListQuery{Names: []string{"*.go"}, Kind: "file", SortBy: "name"}, nil)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(a.MatchedCount), "matches")
	}
}
