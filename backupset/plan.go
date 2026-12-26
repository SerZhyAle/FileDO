package backupset

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/windows"

	"filedo/backupzip"
	"filedo/fsx"
	"filedo/inspectrule"
)

const maxSlotLabelRunes = 64

// PlanOptions tunes dry-run planning of a backup set.
type PlanOptions struct {
	// IsLink reports whether a path is a link-like reparse point (junction,
	// symlink, mount point). Nil uses the default Windows reparse-tag check
	// (data reparse points such as cloud files are not treated as links).
	IsLink func(path string) bool
	// SkipLinks records and skips links instead of failing the plan.
	SkipLinks bool
	// Stop aborts the walk with backupzip.ErrStopped when it returns true.
	Stop func() bool
	// Workers bounds parallel directory inspection inside backupzip.Walk.
	Workers int
}

// PlanItem is one resolved backup-set item with its assigned slot ID and kept entries.
type PlanItem struct {
	ID      string            `json:"id"`
	Kind    string            `json:"kind"`
	Path    string            `json:"path"`
	Label   string            `json:"label,omitempty"`
	Files   int64             `json:"files"`
	Bytes   int64             `json:"bytes"`
	Entries []backupzip.Entry `json:"-"`
}

// PlanResult summarizes a deterministic dry plan for a backup set.
type PlanResult struct {
	Set            *Set               `json:"set"`
	Items          []PlanItem         `json:"items"`
	Files          int64              `json:"files"`
	Bytes          int64              `json:"bytes"`
	Excluded       int64              `json:"excluded"`
	ExcludedByRule []ExcludeRuleCount `json:"excludedByRule,omitempty"`
	SecretExcluded []SecretEntry      `json:"secretExcluded,omitempty"`
	SecretIncluded []SecretEntry      `json:"secretIncluded,omitempty"`
	SkippedLinks   []string           `json:"skippedLinks,omitempty"`
}

// Plan validates set, checks item kinds/links/system-roots/overlaps, walks
// folder items with backupzip.Walk, applies user exclusions and secret-file
// screening, and returns a deterministic plan with unique slot IDs.
func Plan(set *Set, opts PlanOptions) (*PlanResult, error) {
	norm, err := set.Normalize()
	if err != nil {
		return nil, err
	}
	if len(norm.Items) == 0 {
		return nil, fmt.Errorf("backup set %q has no items", norm.Name)
	}
	matcher, err := NewExcludeMatcher(norm.Excludes)
	if err != nil {
		return nil, err
	}
	tracker := NewExcludeTracker(matcher)
	screener := NewSecretScreener(norm.SecretIncludes)
	isLink := opts.IsLink
	if isLink == nil {
		isLink = defaultIsLink
	}

	type resolvedItem struct {
		item        Item
		slotID      string
		fi          os.FileInfo
		skippedLink bool
		isVolRoot   bool
	}
	resolved := make([]resolvedItem, len(norm.Items))
	res := &PlanResult{
		Set:   norm,
		Items: make([]PlanItem, len(norm.Items)),
	}

	for i, it := range norm.Items {
		if opts.Stop != nil && opts.Stop() {
			return nil, backupzip.ErrStopped
		}
		slotID := makeSlotID(i, it)
		if isSystemVolumeRoot(it.Path) {
			return nil, fmt.Errorf("backup set item %q is the system volume root; refusing", it.Path)
		}
		lfi, lerr := os.Lstat(it.Path)
		link := isLink(it.Path) || (lerr == nil && lfi.Mode()&fs.ModeSymlink != 0)
		if link {
			if !opts.SkipLinks {
				return nil, &backupzip.LinkError{Path: it.Path}
			}
			res.SkippedLinks = append(res.SkippedLinks, it.Path)
			resolved[i] = resolvedItem{item: it, slotID: slotID, skippedLink: true}
			continue
		}
		fi, serr := os.Stat(it.Path)
		if serr != nil {
			return nil, fmt.Errorf("cannot read backup set item %q: %w", it.Path, serr)
		}
		switch it.Kind {
		case ItemKindDir:
			if !fi.IsDir() {
				return nil, fmt.Errorf("backup set item %q is not a directory", it.Path)
			}
		case ItemKindFile:
			if fi.IsDir() {
				return nil, fmt.Errorf("backup set item %q is a directory, not a file", it.Path)
			}
			if !fi.Mode().IsRegular() && fi.Mode()&fs.ModeIrregular == 0 {
				return nil, fmt.Errorf("backup set item %q is neither a regular file nor a directory", it.Path)
			}
		}
		volRoot := false
		if it.Kind == ItemKindDir {
			if id, idErr := fsx.IdentityOf(it.Path); idErr == nil {
				volRoot = id.IsVolumeRoot()
			}
		}
		resolved[i] = resolvedItem{
			item:      it,
			slotID:    slotID,
			fi:        fi,
			isVolRoot: volRoot,
		}
	}

	for i := 0; i < len(resolved); i++ {
		if resolved[i].skippedLink {
			continue
		}
		for j := i + 1; j < len(resolved); j++ {
			if resolved[j].skippedLink {
				continue
			}
			overlap, oerr := fsx.Overlap(resolved[i].item.Path, resolved[j].item.Path)
			if oerr != nil {
				return nil, fmt.Errorf("cannot compare backup set items %q and %q: %w", resolved[i].item.Path, resolved[j].item.Path, oerr)
			}
			if overlap {
				return nil, fmt.Errorf("backup set items %q and %q duplicate or overlap each other", resolved[i].item.Path, resolved[j].item.Path)
			}
		}
	}

	for i, ri := range resolved {
		if opts.Stop != nil && opts.Stop() {
			return nil, backupzip.ErrStopped
		}
		pi := PlanItem{
			ID:    ri.slotID,
			Kind:  ri.item.Kind,
			Path:  ri.item.Path,
			Label: ri.item.Label,
		}
		if ri.skippedLink {
			res.Items[i] = pi
			continue
		}
		if ri.item.Kind == ItemKindFile {
			if _, excluded := tracker.Match(ri.item, ri.item.Path, "", false); excluded {
				res.Items[i] = pi
				continue
			}
			base := filepath.Base(ri.item.Path)
			if rule, isSecret := DetectSecret(ri.item.Path, base); isSecret {
				res.SecretIncluded = append(res.SecretIncluded, SecretEntry{
					ItemID: ri.slotID,
					Path:   ri.item.Path,
					Rel:    base,
					Rule:   rule,
					Reason: SecretReasonDirectFile,
				})
			}
			pi.Entries = []backupzip.Entry{{
				Rel:     base,
				Path:    ri.item.Path,
				Dir:     false,
				Size:    ri.fi.Size(),
				ModTime: ri.fi.ModTime(),
				Attrs:   fsx.AttrsOf(ri.fi),
			}}
			pi.Files = 1
			pi.Bytes = ri.fi.Size()
			res.Items[i] = pi
			res.Files += pi.Files
			res.Bytes += pi.Bytes
			continue
		}

		walked, werr := backupzip.Walk(ri.item.Path, backupzip.WalkOptions{
			IsLink:     isLink,
			SkipLinks:  opts.SkipLinks,
			SkipSystem: ri.isVolRoot,
			Stop:       opts.Stop,
			Workers:    opts.Workers,
			Exclude: func(full, rel string, dir bool) bool {
				_, matched := tracker.Match(ri.item, full, rel, dir)
				return matched
			},
		})
		if werr != nil {
			return nil, werr
		}
		for _, sl := range walked.SkippedLinks {
			res.SkippedLinks = append(res.SkippedLinks, ri.slotID+"/"+sl)
		}
		kept := make([]backupzip.Entry, 0, len(walked.Entries))
		for _, e := range walked.Entries {
			if e.Dir {
				kept = append(kept, e)
				continue
			}
			if rule, isSecret := DetectSecret(e.Path, e.Rel); isSecret {
				if _, optedIn := screener.IsIncluded(e.Path, e.Rel); optedIn {
					res.SecretIncluded = append(res.SecretIncluded, SecretEntry{
						ItemID: ri.slotID,
						Path:   e.Path,
						Rel:    e.Rel,
						Rule:   rule,
						Reason: SecretReasonIncludeSecret,
					})
				} else {
					res.SecretExcluded = append(res.SecretExcluded, SecretEntry{
						ItemID: ri.slotID,
						Path:   e.Path,
						Rel:    e.Rel,
						Rule:   rule,
						Reason: SecretReasonExcludedDefault,
					})
					continue
				}
			}
			kept = append(kept, e)
			pi.Files++
			pi.Bytes += e.Size
		}
		pi.Entries = kept
		res.Items[i] = pi
		res.Files += pi.Files
		res.Bytes += pi.Bytes
	}

	res.ExcludedByRule = tracker.Counts()
	res.Excluded = tracker.Total()
	return res, nil
}

func makeSlotID(index int, item Item) string {
	prefix := fmt.Sprintf("%02d_", index+1)
	raw := strings.TrimSpace(item.Label)
	if raw == "" {
		raw = defaultItemLabel(item.Path)
	}
	safe := sanitizeSlotLabel(raw)
	id := prefix + safe
	if backupzip.CheckName(id) != nil {
		return prefix + "item"
	}
	return id
}

func defaultItemLabel(absPath string) string {
	if isDriveRootSpelling(absPath) {
		return strings.ToUpper(absPath[:1]) + "-drive"
	}
	if strings.HasPrefix(absPath, `\\`) {
		trimmed := strings.TrimPrefix(absPath, `\\`)
		parts := strings.Split(trimmed, `\`)
		nonEmpty := make([]string, 0, len(parts))
		for _, p := range parts {
			if p != "" {
				nonEmpty = append(nonEmpty, p)
			}
		}
		if len(nonEmpty) == 2 {
			return nonEmpty[1]
		}
		if len(nonEmpty) > 2 {
			return nonEmpty[len(nonEmpty)-1]
		}
		return "share"
	}
	return filepath.Base(absPath)
}

func sanitizeSlotLabel(raw string) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(raw) {
		if count >= maxSlotLabelRunes {
			break
		}
		switch {
		case r < 0x20 || r == 0x7f:
			b.WriteByte('_')
		case strings.ContainsRune(`<>:"|?*\/`, r):
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
		count++
	}
	s := strings.TrimSpace(strings.TrimRight(b.String(), ". "))
	if s == "" || s == "." || s == ".." {
		return "item"
	}
	return s
}

func defaultIsLink(p string) bool {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(p))
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return false
	}
	var fd windows.Win32finddata
	h, err := windows.FindFirstFile(name, &fd)
	if err != nil {
		return true
	}
	windows.FindClose(h)
	return !inspectrule.DataReparseTag(fd.Reserved0)
}

var (
	sysVolOnce sync.Once
	sysVolID   fsx.Identity
	sysVolErr  error
)

func systemVolume() (fsx.Identity, error) {
	sysVolOnce.Do(func() {
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = os.Getenv("windir")
		}
		if root == "" {
			root = `C:\Windows`
		}
		id, err := fsx.IdentityOf(root)
		if err != nil {
			sysVolErr = err
			return
		}
		sysVolID, sysVolErr = fsx.IdentityOf(id.Volume)
	})
	return sysVolID, sysVolErr
}

func isSystemVolumeRoot(p string) bool {
	sys, err := systemVolume()
	if err != nil {
		return strings.EqualFold(p, `C:\`)
	}
	id, err := fsx.IdentityOf(p)
	if err != nil {
		return false
	}
	return id.IsVolumeRoot() && id.VolSerial == sys.VolSerial
}
