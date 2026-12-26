package backupset

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"time"

	"filedo/backupzip"
	"filedo/fsx"
)

// PackOptions tunes Pack. The fields it shares with backupzip.PackOptions mean
// the same there.
type PackOptions struct {
	Level           int
	Stop            func() bool
	Progress        func(files, bytes int64) // counts include the manifest
	Workers         int
	Keep            bool // leave the verified zip under its partial name
	RegisterCleanup func(func()) func()
	Now             time.Time // manifest createdAt; zero means now
}

// PackResult is what Pack wrote. Pack.Files and Pack.Bytes include the manifest.
type PackResult struct {
	Pack     backupzip.PackResult
	Manifest Manifest
}

// Pack writes the planned set into one ordinary zip at dst, one numbered folder
// per item plus the root manifest, and reads it back with VerifyParallel. A
// file that changed since the plan fails the pack. When the read-back fails the
// zip is removed: it is this run's own file.
func Pack(dst string, plan *PlanResult, o PackOptions) (PackResult, error) {
	if plan == nil || plan.Set == nil {
		return PackResult{}, errors.New("backupset: nothing was planned")
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	m, walked := buildArchive(plan, now.UTC())
	if err := m.Validate(); err != nil {
		return PackResult{}, err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return PackResult{}, err
	}
	walked.Entries = append(walked.Entries, backupzip.Entry{Rel: ManifestEntryName, Size: int64(len(data)), ModTime: now})
	walked.Files++
	walked.Bytes += int64(len(data))

	res, err := backupzip.Pack(dst, walked, backupzip.PackOptions{
		Level:           o.Level,
		Name:            plan.Set.Name,
		Stop:            o.Stop,
		Progress:        o.Progress,
		Workers:         o.Workers,
		Keep:            o.Keep,
		RegisterCleanup: o.RegisterCleanup,
		Open: func(e backupzip.Entry) (io.ReadCloser, error) {
			// Only the manifest has no path on disk.
			if e.Path == "" && e.Rel == ManifestEntryName {
				return io.NopCloser(bytes.NewReader(data)), nil
			}
			return os.Open(e.Path)
		},
	})
	if err != nil {
		return PackResult{}, err
	}
	if err := backupzip.VerifyParallel(res.Path, res.Files, res.Bytes, max(o.Workers, 1), o.Stop); err != nil {
		if rerr := os.Remove(res.Path); rerr != nil {
			err = errors.Join(err, rerr)
		}
		return PackResult{}, err
	}
	return PackResult{Pack: res, Manifest: m}, nil
}

// buildArchive turns a plan into the manifest and the combined slot entries. An
// item the plan skipped (a link) or excluded (a single file) has neither.
func buildArchive(plan *PlanResult, createdAt time.Time) (Manifest, backupzip.Walked) {
	host, _ := os.Hostname()
	profile := os.Getenv("USERPROFILE")
	local := os.Getenv("LOCALAPPDATA")
	roaming := os.Getenv("APPDATA")
	m := Manifest{
		SchemaVersion:     ManifestSchemaVersion,
		Format:            ManifestFormat,
		SetName:           plan.Set.Name,
		CreatedAt:         createdAt,
		SourceHost:        host,
		SourceUser:        os.Getenv("USERNAME"),
		SourceUserProfile: profile,
		Items:             []ManifestItem{},
		ExcludedSummary: ExcludedSummary{
			UserExcluded:   plan.Excluded,
			SecretExcluded: int64(len(plan.SecretExcluded)),
			SecretIncluded: int64(len(plan.SecretIncluded)),
			SkippedLinks:   int64(len(plan.SkippedLinks)),
		},
	}
	var w backupzip.Walked
	for _, it := range plan.Items {
		if slices.Contains(plan.SkippedLinks, it.Path) || (it.Kind == ItemKindFile && len(it.Entries) == 0) {
			continue
		}
		m.Items = append(m.Items, ManifestItem{
			ID:           it.ID,
			Kind:         it.Kind,
			OriginalPath: it.Path,
			PortablePath: portablePath(it.Path, profile, local, roaming),
			ZipPrefix:    it.ID + "/",
			Files:        it.Files,
			Bytes:        it.Bytes,
		})
		// The slot folder itself, so an empty source folder survives.
		slot := backupzip.Entry{Rel: it.ID, Dir: true, ModTime: createdAt}
		if it.Kind == ItemKindDir {
			if fi, err := os.Stat(it.Path); err == nil {
				slot.ModTime, slot.Attrs = fi.ModTime(), fsx.AttrsOf(fi)
			}
		}
		w.Entries = append(w.Entries, slot)
		for _, e := range it.Entries {
			e.Rel = it.ID + "/" + e.Rel
			w.Entries = append(w.Entries, e)
		}
		w.Files += it.Files
		w.Bytes += it.Bytes
	}
	return m, w
}
