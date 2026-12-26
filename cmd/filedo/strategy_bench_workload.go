package main

// The strategy bench workload generator (FILEDO-0601): seeded file classes,
// byte-identical for the same seed. Everything random is derived from
// SHA-256 and ChaCha8, both fixed by their specifications, so a seed names the
// same tree on every machine and toolchain.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
)

// benchClass is one workload: how many files of which sizes in which layout.
type benchClass struct {
	Name     string `json:"name"`
	Size     string `json:"size"`
	Count    string `json:"count"`
	Layout   string `json:"layout"`
	Files    int    `json:"files"`
	MinBytes int64  `json:"minBytes"`
	MaxBytes int64  `json:"maxBytes"`
}

const (
	benchLayoutFlat = "flat"
	benchLayoutDeep = "deep"
)

// benchProfileClasses lays out size x count x layout for a profile. `smoke`
// keeps the same shape at sizes that only prove the plumbing.
func benchProfileClasses(profile string) ([]benchClass, error) {
	type size struct {
		name      string
		min, max  int64
		few, many int
	}
	const k, m = int64(1) << 10, int64(1) << 20
	var sizes []size
	switch profile {
	case "standard":
		sizes = []size{
			{"tiny", 100, 4 * k, 200, 5000},
			{"small", 4 * k, 128 * k, 100, 2000},
			{"medium", 256 * k, 4 * m, 20, 200},
			{"large", 16 * m, 64 * m, 4, 16},
			{"huge", 256 * m, 512 * m, 1, 4},
		}
	case "smoke":
		sizes = []size{
			{"tiny", 1, 512, 5, 20},
			{"small", 1 * k, 4 * k, 4, 12},
			{"medium", 16 * k, 64 * k, 2, 6},
			{"large", 128 * k, 256 * k, 1, 3},
			{"huge", 512 * k, 1 * m, 1, 2},
		}
	default:
		return nil, fmt.Errorf("unknown profile %q (standard or smoke)", profile)
	}
	var out []benchClass
	for _, s := range sizes {
		for _, count := range []string{"few", "many"} {
			files := s.few
			if count == "many" {
				files = s.many
			}
			for _, layout := range []string{benchLayoutFlat, benchLayoutDeep} {
				out = append(out, benchClass{
					Name: s.name + "-" + count + "-" + layout,
					Size: s.name, Count: count, Layout: layout,
					Files: files, MinBytes: s.min, MaxBytes: s.max,
				})
			}
		}
	}
	return out, nil
}

// selectBenchClasses keeps the classes a comma list names: a full name or a
// leading part of it (`tiny`, `tiny-many`, `tiny-many-deep`).
func selectBenchClasses(all []benchClass, list string) ([]benchClass, error) {
	if list == "" {
		return all, nil
	}
	want := map[string]bool{}
	for _, token := range strings.Split(list, ",") {
		token = strings.ToLower(strings.TrimSpace(token))
		found := false
		for _, c := range all {
			if c.Name == token || strings.HasPrefix(c.Name, token+"-") {
				want[c.Name], found = true, true
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown class %q", token)
		}
	}
	var out []benchClass
	for _, c := range all {
		if want[c.Name] {
			out = append(out, c)
		}
	}
	return out, nil
}

// benchFileKey is the 32 bytes everything about one file is derived from.
func benchFileKey(seed uint64, class string, index int, purpose string) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%d|%s", seed, class, index, purpose)))
}

func benchFileSize(seed uint64, c benchClass, index int) int64 {
	key := benchFileKey(seed, c.Name, index, "size")
	span := uint64(c.MaxBytes-c.MinBytes) + 1
	return c.MinBytes + int64(binary.LittleEndian.Uint64(key[:8])%span)
}

// benchFileRel is the file's slash-separated path inside the class tree. A deep
// layout nests one to five levels with four folders per level.
func benchFileRel(c benchClass, index int) string {
	name := fmt.Sprintf("f%06d.bin", index)
	if c.Layout != benchLayoutDeep {
		return name
	}
	var parts []string
	for level, n := 0, index/5; level <= index%5; level, n = level+1, n/4 {
		parts = append(parts, fmt.Sprintf("d%d_%d", level+1, n%4))
	}
	return strings.Join(append(parts, name), "/")
}

// benchEntry is what a byte check compares: size and content digest.
type benchEntry struct {
	Size   int64
	SHA256 string
}

// benchManifest maps a slash-separated relative path to its entry.
type benchManifest map[string]benchEntry

func (m benchManifest) bytes() (total int64) {
	for _, e := range m {
		total += e.Size
	}
	return total
}

// benchReader stops a long copy when the run is stopped.
type benchReader struct {
	ctx context.Context
	r   io.Reader
}

func (b benchReader) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return b.r.Read(p)
}

// generateBenchTree writes the class tree under root, which must not exist yet,
// and returns the manifest of what it wrote.
func generateBenchTree(ctx context.Context, root string, seed uint64, c benchClass) (benchManifest, error) {
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		return nil, err
	}
	manifest := make(benchManifest, c.Files)
	buf := make([]byte, 1<<20)
	for i := 0; i < c.Files; i++ {
		if err := ctx.Err(); err != nil {
			return manifest, err
		}
		rel := benchFileRel(c, i)
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return manifest, err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return manifest, err
		}
		size, sum := benchFileSize(seed, c, i), sha256.New()
		source := benchReader{ctx, io.LimitReader(rand.NewChaCha8(benchFileKey(seed, c.Name, i, "data")), size)}
		_, err = io.CopyBuffer(io.MultiWriter(f, sum), source, buf)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return manifest, err
		}
		manifest[rel] = benchEntry{Size: size, SHA256: hex.EncodeToString(sum.Sum(nil))}
	}
	return manifest, nil
}

// readBenchTree reads every file under root back from disk.
func readBenchTree(ctx context.Context, root string) (benchManifest, error) {
	manifest := benchManifest{}
	buf := make([]byte, 1<<20)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		sum := sha256.New()
		n, err := io.CopyBuffer(sum, benchReader{ctx, f}, buf)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		manifest[filepath.ToSlash(rel)] = benchEntry{Size: n, SHA256: hex.EncodeToString(sum.Sum(nil))}
		return nil
	})
	return manifest, err
}

// diffBenchManifests names the first difference, or returns "" when the two
// trees hold the same files with the same bytes.
func diffBenchManifests(want, got benchManifest) string {
	for rel, w := range want {
		g, ok := got[rel]
		if !ok {
			return "missing " + rel
		}
		if g != w {
			return "content differs: " + rel
		}
	}
	if len(got) != len(want) {
		return fmt.Sprintf("%d files expected, %d found", len(want), len(got))
	}
	return ""
}
