package backupset

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"filedo/backupzip"
)

const (
	// ManifestEntryName is the root entry that describes a backup-set archive.
	ManifestEntryName = "filedo-backup-set.json"
	// ManifestSchemaVersion is the manifest schema this build writes and reads.
	ManifestSchemaVersion = 1
	// ManifestFormat names the manifest's document type.
	ManifestFormat = "filedo-backup-set"

	// maxManifestBytes bounds what ReadManifest loads into memory.
	maxManifestBytes = 16 << 20
)

var (
	// ErrNoManifest is an archive without the root manifest entry.
	ErrNoManifest = errors.New("backupset: the archive is not a backup set")
	// ErrBadManifest is a manifest this build refuses.
	ErrBadManifest = errors.New("backupset: the backup set manifest is not valid")
)

// Manifest is the self-describing map stored at the root of a set archive.
type Manifest struct {
	SchemaVersion     int             `json:"schemaVersion"`
	Format            string          `json:"format"`
	SetName           string          `json:"setName"`
	CreatedAt         time.Time       `json:"createdAt"`
	SourceHost        string          `json:"sourceHost"`
	SourceUser        string          `json:"sourceUser"`
	SourceUserProfile string          `json:"sourceUserProfile"`
	Items             []ManifestItem  `json:"items"`
	ExcludedSummary   ExcludedSummary `json:"excludedSummary"`
}

// ManifestItem records where one slot of the archive came from.
type ManifestItem struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	OriginalPath string `json:"originalPath"`
	PortablePath string `json:"portablePath"`
	ZipPrefix    string `json:"zipPrefix"` // "<id>/"
	Files        int64  `json:"files"`
	Bytes        int64  `json:"bytes"`
}

// ExcludedSummary counts what the plan left out or opted in. It never names a
// secret file or carries its content.
type ExcludedSummary struct {
	UserExcluded   int64 `json:"userExcluded"`
	SecretExcluded int64 `json:"secretExcluded"`
	SecretIncluded int64 `json:"secretIncluded"`
	SkippedLinks   int64 `json:"skippedLinks"`
}

// portablePath replaces the profile folder p lies under with its variable.
// The application-data folders come first because they are inside the profile.
func portablePath(p, profile, localAppData, appData string) string {
	for _, v := range []struct{ name, dir string }{
		{"{LOCALAPPDATA}", localAppData},
		{"{APPDATA}", appData},
		{"{USERPROFILE}", profile},
	} {
		dir := strings.TrimRight(v.dir, `\/`)
		if dir == "" || len(p) < len(dir) || !strings.EqualFold(p[:len(dir)], dir) {
			continue
		}
		if rest := p[len(dir):]; rest == "" || rest[0] == '\\' || rest[0] == '/' {
			return v.name + rest
		}
	}
	return p
}

// Validate checks the schema, the format and every item's slot.
func (m *Manifest) Validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{ErrBadManifest}, a...)...)
	}
	if m.SchemaVersion != ManifestSchemaVersion {
		return bad("unsupported schemaVersion %d (want %d)", m.SchemaVersion, ManifestSchemaVersion)
	}
	if m.Format != ManifestFormat {
		return bad("unknown format %q", m.Format)
	}
	if err := ValidateName(m.SetName); err != nil {
		return bad("%v", err)
	}
	seen := make(map[string]bool, len(m.Items))
	for i, it := range m.Items {
		if it.Kind != ItemKindDir && it.Kind != ItemKindFile {
			return bad("item %d has kind %q", i+1, it.Kind)
		}
		if err := backupzip.CheckName(it.ID); err != nil || strings.ContainsAny(it.ID, `/\`) {
			return bad("item %d has an unsafe id %q", i+1, it.ID)
		}
		if it.ZipPrefix != it.ID+"/" {
			return bad("item %d has zipPrefix %q, want %q", i+1, it.ZipPrefix, it.ID+"/")
		}
		key := strings.Map(unicode.ToUpper, it.ID)
		if seen[key] {
			return bad("two items share the slot %q", it.ID)
		}
		seen[key] = true
		if it.OriginalPath == "" || it.Files < 0 || it.Bytes < 0 {
			return bad("item %d has no original path or a negative count", i+1)
		}
	}
	return nil
}

// ReadManifest screens every entry of the archive and returns its validated
// manifest. It returns ErrNoManifest for an ordinary zip, ErrBadManifest for a
// manifest it refuses and backupzip.ErrHostileEntry for an unsafe entry.
func ReadManifest(zipPath string) (*Manifest, error) {
	zr, err := backupzip.OpenReader(zipPath)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, err
	}
	defer zr.Close()

	entries, err := backupzip.ScreenEntries(zr.File)
	if err != nil {
		return nil, err
	}
	var file *zip.File
	for _, e := range entries {
		if e.Rel == ManifestEntryName && !e.Dir {
			file = e.File
			break
		}
	}
	if file == nil {
		return nil, ErrNoManifest
	}
	rc, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxManifestBytes {
		return nil, fmt.Errorf("%w: larger than %d bytes", ErrBadManifest, maxManifestBytes)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadManifest, err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// IsSetArchive reports whether zipPath is a valid backup-set archive. An
// ordinary zip is (false, nil); a damaged, hostile or invalid one is an error.
func IsSetArchive(zipPath string) (bool, error) {
	_, err := ReadManifest(zipPath)
	if errors.Is(err, ErrNoManifest) {
		return false, nil
	}
	return err == nil, err
}
