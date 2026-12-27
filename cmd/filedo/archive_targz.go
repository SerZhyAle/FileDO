//go:build windows

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"filedo/fsx"
	"filedo/inspectrule"
)

// Gzip tar archives with explicit Unix modes (FILEDO-0463), for a Linux or macOS hand-off made on Windows:
//
//	filedo archive <folder-or-file> to <file>.tar.gz [mode <glob>=<octal>].. [mtime <rfc3339>]
//	filedo archive list <file>.tar.gz
//	filedo archive extract <file>.tar.gz to <dir> [--replace]
//
// Members are written in sorted order with uid/gid 0, no owner names and an empty gzip header, so two
// runs with the same words and the same mtime give byte-identical files. A file member gets 0644 and a
// folder member 0755 unless a mode rule matches; the last matching rule wins. A rule without '/' matches
// the member's base name, a rule with '/' the member path below the source. The written file is read
// back and compared (names, modes, sizes, SHA-256) before it takes its final name.

func isTarGzPath(p string) bool {
	l := strings.ToLower(p)
	return strings.HasSuffix(l, ".tar.gz") || strings.HasSuffix(l, ".tgz")
}

// tarGzCreateRequested reports whether archive args name a .tar.gz destination with `to`.
func tarGzCreateRequested(args []string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--" {
			return false
		}
		if l := strings.ToLower(args[i]); (l == "to" || l == "--to") && isTarGzPath(args[i+1]) {
			return true
		}
	}
	return false
}

// tarGzEntryRequested reports whether a list/extract subcommand names a .tar.gz archive.
func tarGzEntryRequested(args []string) bool {
	if len(args) < 2 || (args[0] != "list" && args[0] != "extract") {
		return false
	}
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") {
			return isTarGzPath(a)
		}
	}
	return false
}

type tarModeRule struct {
	glob string
	mode int64
}

type tarGzOpts struct {
	sub     string // "", "list", "extract"
	sources []string
	to      string
	rules   []tarModeRule
	mtime   *time.Time
	replace bool
	hash    bool
	archive string
}

func parseTarGzArgs(args []string) (*tarGzOpts, error) {
	o := &tarGzOpts{}
	i := 0
	if len(args) > 0 && (args[0] == "list" || args[0] == "extract") {
		o.sub = args[0]
		i = 1
	}
	endOpts := false
	for ; i < len(args); i++ {
		t := args[i]
		lt := strings.ToLower(t)
		if !endOpts && t == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			o.sources = append(o.sources, t)
			continue
		}
		switch {
		case lt == "nohist" || lt == "no_history":
		case lt == "to" || lt == "--to" || ((lt == "--out" || lt == "-out") && o.sub == "extract"):
			if i+1 >= len(args) {
				return nil, exitClassf(10, "%s needs a path", t)
			}
			o.to = args[i+1]
			i++
		case (lt == "mode" || lt == "--mode") && o.sub == "":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "mode needs <path-glob>=<octal>, for example mode *.sh=0755")
			}
			r, err := parseTarModeRule(args[i+1])
			if err != nil {
				return nil, err
			}
			o.rules = append(o.rules, r)
			i++
		case (lt == "mtime" || lt == "--mtime") && o.sub == "":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "mtime needs a time such as 2026-01-01T00:00:00Z")
			}
			tm, err := time.Parse(time.RFC3339, args[i+1])
			if err != nil {
				return nil, exitClassf(10, "mtime takes an RFC 3339 time such as 2026-01-01T00:00:00Z, not %q", args[i+1])
			}
			tm = tm.UTC().Truncate(time.Second)
			o.mtime = &tm
			i++
		case (lt == "--replace" || lt == "-replace" || lt == "replace") && o.sub == "extract":
			o.replace = true
		case (lt == "--no-undo" || lt == "--permanent") && o.sub == "extract":
			// A .tar.gz extract keeps no undo record; the flag is accepted like on a zip.
		case (lt == "--hash" || lt == "-hash") && o.sub == "":
			o.hash = true
		case strings.HasPrefix(t, "-"):
			if _, serr := os.Lstat(t); serr == nil && o.sub == "" {
				o.sources = append(o.sources, t)
				continue
			}
			return nil, exitClassf(10, "unknown option %q for a .tar.gz archive", t)
		default:
			o.sources = append(o.sources, t)
		}
	}
	switch o.sub {
	case "":
		if len(o.sources) != 1 {
			return nil, exitClassf(10, "a .tar.gz archive takes one folder or file: filedo archive <folder> to <file>.tar.gz [mode <glob>=<octal>].. [mtime <rfc3339>]")
		}
	case "list":
		if len(o.sources) != 1 || o.to != "" {
			return nil, exitClassf(10, "archive list takes one archive path: filedo archive list <file>.tar.gz")
		}
		o.archive = o.sources[0]
	case "extract":
		if len(o.sources) != 1 || strings.TrimSpace(o.to) == "" {
			return nil, exitClassf(10, "archive extract of a .tar.gz needs the folder: filedo archive extract <file>.tar.gz to <dir> [--replace]")
		}
		o.archive = o.sources[0]
	}
	return o, nil
}

func parseTarModeRule(s string) (tarModeRule, error) {
	eq := strings.LastIndex(s, "=")
	if eq <= 0 || eq == len(s)-1 {
		return tarModeRule{}, exitClassf(10, "mode takes <path-glob>=<octal>, for example mode *.sh=0755; got %q", s)
	}
	glob := strings.ReplaceAll(s[:eq], `\`, "/")
	if _, err := path.Match(glob, ""); err != nil {
		return tarModeRule{}, exitClassf(10, "mode: %q is not a valid glob", s[:eq])
	}
	m, err := strconv.ParseInt(s[eq+1:], 8, 32)
	if err != nil || m < 0 || m > 0o7777 {
		return tarModeRule{}, exitClassf(10, "mode: %q is not an octal mode from 0 to 7777", s[eq+1:])
	}
	return tarModeRule{glob: glob, mode: m}, nil
}

// tarMemberMode resolves the mode of a member; rel is the path below the source ("" for the source root).
func tarMemberMode(rules []tarModeRule, rel string, dir bool) int64 {
	mode := int64(0o644)
	if dir {
		mode = 0o755
	}
	for _, r := range rules {
		subject := path.Base(rel)
		if strings.Contains(r.glob, "/") {
			subject = rel
		}
		if inspectrule.Glob(r.glob, subject) {
			mode = r.mode
		}
	}
	return mode
}

type tarPlanEntry struct {
	abs  string
	name string // member name
	rel  string // below the source
	dir  bool
	size int64
	mode int64
	mod  time.Time
	sum  [32]byte
}

func handleTarGzCommand(args []string, hl *HistoryLogger) error {
	o, err := parseTarGzArgs(args)
	target := ""
	if o != nil {
		target = strings.Join(o.sources, " ")
	}
	verb := "archive"
	if o != nil && o.sub != "" {
		verb = "archive " + o.sub
	}
	hl.SetCommand("archive", target, verb)
	beginRun(runActs, "archive", target, append([]string{"archive"}, args...))
	if perr := refusePlanOutUnsupported("archive"); perr != nil {
		return perr
	}
	if err != nil {
		return err
	}
	switch o.sub {
	case "list":
		if isDryRun() {
			return refuseDryRunOnReadOnly("archive list", "listing archive entries is read-only")
		}
		return runTarGzList(o)
	case "extract":
		return runTarGzExtract(o)
	}
	restoreModes, rmErr := applyPendingRunModes("archive")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	return runTarGzCreate(o)
}

func planTarGz(o *tarGzOpts) ([]*tarPlanEntry, error) {
	src, err := fsx.Abs(o.sources[0])
	if err != nil {
		return nil, preRunError(err)
	}
	st, err := os.Lstat(src)
	if err != nil {
		return nil, preRunError(err)
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, exitClassf(10, "%s is a link; a .tar.gz archive takes a real folder or file", src)
	}
	base := filepath.Base(src)
	var plan []*tarPlanEntry
	add := func(abs, rel string, fi os.FileInfo) {
		name := base
		if rel != "" {
			name = base + "/" + rel
		}
		e := &tarPlanEntry{abs: abs, rel: rel, dir: fi.IsDir(), size: fi.Size(), mod: fi.ModTime().UTC().Truncate(time.Second)}
		subject := rel
		if subject == "" {
			subject = base
		}
		e.mode = tarMemberMode(o.rules, subject, e.dir)
		if e.dir {
			name += "/"
			e.size = 0
		}
		e.name = name
		if o.mtime != nil {
			e.mod = *o.mtime
		}
		plan = append(plan, e)
	}
	if !st.IsDir() {
		add(src, "", st)
		return plan, nil
	}
	add(src, "", st)
	werr := fsx.Walk(src, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if p == src {
			return nil
		}
		if fi.Mode()&os.ModeSymlink != 0 || (!fi.IsDir() && !fi.Mode().IsRegular()) {
			return exitClassf(10, "%s is a link or a special file; a .tar.gz archive holds folders and plain files only", p)
		}
		rel, rerr := fsx.Rel(src, p)
		if rerr != nil {
			return rerr
		}
		add(p, filepath.ToSlash(rel), fi)
		return nil
	})
	if werr != nil {
		return nil, preRunError(werr)
	}
	sort.Slice(plan, func(i, j int) bool { return plan[i].name < plan[j].name })
	return plan, nil
}

func tarHeaderFor(e *tarPlanEntry) *tar.Header {
	h := &tar.Header{Name: e.name, Mode: e.mode, ModTime: e.mod, Size: e.size, Typeflag: tar.TypeReg}
	if e.dir {
		h.Typeflag = tar.TypeDir
	}
	return h
}

func runTarGzCreate(o *tarGzOpts) error {
	dest, err := fsx.Abs(o.to)
	if err != nil {
		return preRunError(err)
	}
	if _, serr := os.Lstat(dest); serr == nil {
		return exitClassf(10, "%s already exists; name a new file with to", dest)
	}
	plan, err := planTarGz(o)
	if err != nil {
		return err
	}
	var files, bytesTotal int64
	for _, e := range plan {
		if !e.dir {
			files++
			bytesTotal += e.size
		}
	}
	runData("archive", dest)
	runNumber("entryCount", len(plan))
	runNumber("fileCount", files)
	runNumber("bytes", bytesTotal)
	if isDryRun() {
		fmt.Printf("Dry run: would write %d member(s), %s, to %s\n", len(plan), formatBytesInt64(bytesTotal), dest)
		return nil
	}
	if merr := os.MkdirAll(filepath.Dir(dest), 0o755); merr != nil {
		return preRunError(merr)
	}
	partial := fsx.PartialName(dest)
	if werr := writeTarGz(partial, plan); werr != nil {
		os.Remove(partial)
		return werr
	}
	if verr := verifyTarGz(partial, plan); verr != nil {
		os.Remove(partial)
		return fmt.Errorf("archive: %s failed read-back verification: %w", dest, verr)
	}
	if rerr := renameNoReplace(partial, dest); rerr != nil {
		os.Remove(partial)
		return preRunError(rerr)
	}
	if o.hash || isVerifiedMode() {
		if herr := recordProducedArchiveHash(dest, producedHash{}, false); herr != nil {
			return herr
		}
	}
	fmt.Printf("Archived %d member(s), %s, to %s (read back and verified)\n", len(plan), formatBytesInt64(bytesTotal), dest)
	return nil
}

func writeTarGz(out string, plan []*tarPlanEntry) error {
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return preRunError(err)
	}
	gz, _ := gzip.NewWriterLevel(f, gzip.BestCompression)
	tw := tar.NewWriter(gz)
	werr := func() error {
		for _, e := range plan {
			if err := tw.WriteHeader(tarHeaderFor(e)); err != nil {
				return err
			}
			if e.dir {
				continue
			}
			sf, err := os.Open(e.abs)
			if err != nil {
				return err
			}
			h := sha256.New()
			n, err := io.Copy(io.MultiWriter(tw, h), io.LimitReader(sf, e.size))
			sf.Close()
			if err != nil {
				return err
			}
			if n != e.size {
				return fmt.Errorf("%s changed while it was archived (%d B read, %d B expected)", e.abs, n, e.size)
			}
			copy(e.sum[:], h.Sum(nil))
		}
		if err := tw.Close(); err != nil {
			return err
		}
		return gz.Close()
	}()
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

func verifyTarGz(p string, plan []*tarPlanEntry) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for i := 0; ; i++ {
		h, err := tr.Next()
		if err == io.EOF {
			if i != len(plan) {
				return fmt.Errorf("%d member(s) read back, %d written", i, len(plan))
			}
			return nil
		}
		if err != nil {
			return err
		}
		if i >= len(plan) {
			return fmt.Errorf("more members read back than written")
		}
		e := plan[i]
		if h.Name != e.name || h.Mode != e.mode || h.Size != e.size || !h.ModTime.Equal(e.mod) {
			return fmt.Errorf("member %q read back as %q mode %o size %d", e.name, h.Name, h.Mode, h.Size)
		}
		if !e.dir {
			s := sha256.New()
			if _, err := io.Copy(s, tr); err != nil {
				return err
			}
			if !bytes.Equal(s.Sum(nil), e.sum[:]) {
				return fmt.Errorf("member %q content differs from the source", e.name)
			}
		}
	}
}

type tarGzEntryRow struct {
	Path     string `json:"path"`
	Type     string `json:"type"`
	Mode     string `json:"mode"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
	Link     string `json:"link,omitempty"`
}

func openTarGz(p string) (*os.File, *tar.Reader, error) {
	norm, err := normalizeInspectTarget(p)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(norm)
	if err != nil {
		return nil, nil, preRunError(err)
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		return nil, nil, preRunError(fmt.Errorf("archive: %q cannot be read as a gzip tar archive: %w", norm, err))
	}
	return f, tar.NewReader(gz), nil
}

func tarTypeName(h *tar.Header) string {
	switch h.Typeflag {
	case tar.TypeDir:
		return "dir"
	case tar.TypeReg, tar.TypeRegA:
		return "file"
	case tar.TypeSymlink:
		return "symlink"
	case tar.TypeLink:
		return "hardlink"
	}
	return "other"
}

func formatTarGzList(archive string, rows []tarGzEntryRow, total int64) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Archive %s: %d %s, %s\n", archive, len(rows), archiveEntryWord(len(rows)), formatBytesInt64(total))
	if len(rows) > 0 {
		fmt.Fprintf(&b, "  %-4s %-8s %10s %-20s %s\n", "Mode", "Type", "Size", "Modified", "Name")
	}
	for _, r := range rows {
		fmt.Fprintf(&b, "  %s %-8s %10d %s %s", r.Mode, r.Type, r.Size, r.Modified, r.Path)
		if r.Link != "" {
			fmt.Fprintf(&b, " -> %s", r.Link)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func runTarGzList(o *tarGzOpts) error {
	f, tr, err := openTarGz(o.archive)
	if err != nil {
		return err
	}
	defer f.Close()
	var rows []tarGzEntryRow
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("archive list: %s is damaged: %w", o.archive, err)
		}
		rows = append(rows, tarGzEntryRow{Path: h.Name, Type: tarTypeName(h), Mode: fmt.Sprintf("%04o", h.Mode&0o7777),
			Size: h.Size, Modified: h.ModTime.UTC().Format("2006-01-02T15:04:05Z"), Link: h.Linkname})
		total += h.Size
	}
	runNumber("entryCount", len(rows))
	runData("archive", o.archive)
	runData("entries", rows)
	fmt.Print(formatTarGzList(o.archive, rows, total))
	return nil
}

// tarSafeRel turns a member name into a relative OS path inside the destination, or explains the refusal.
func tarSafeRel(name string) (string, string) {
	n := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(n, "/") || (len(n) >= 2 && n[1] == ':') || filepath.IsAbs(filepath.FromSlash(n)) {
		return "", "an absolute path"
	}
	for _, part := range strings.Split(n, "/") {
		if part == ".." {
			return "", "a .. escape"
		}
		if strings.ContainsAny(part, ":<>\"|?*") {
			return "", "a name Windows cannot hold"
		}
	}
	c := path.Clean(n)
	if c == "." || c == "" {
		return "", ""
	}
	return filepath.FromSlash(c), ""
}

type tarExtractItem struct {
	h    *tar.Header
	rel  string
	link string // resolved link target rel, for links
}

func runTarGzExtract(o *tarGzOpts) error {
	dest, err := fsx.Abs(o.to)
	if err != nil {
		return preRunError(err)
	}
	// Pass 1: read every header and refuse the whole archive before anything is written.
	f, tr, err := openTarGz(o.archive)
	if err != nil {
		return err
	}
	if file := fileInPlaceOfFolder(dest); file != "" {
		f.Close()
		return linkRefusal(10, reasonConflict, "archive extract: %s is a file, so the target folder %s cannot be made; nothing was written", file, dest)
	}
	var items []tarExtractItem
	var files, bytes int64
	inTheWay := newFolderClashCache()
	sizes := map[string]int64{} // a hard link is written as a copy of its file
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			f.Close()
			return fmt.Errorf("archive extract: %s is damaged: %w", o.archive, err)
		}
		rel, why := tarSafeRel(h.Name)
		if why != "" {
			f.Close()
			return exitClassf(10, "archive extract: refused, member %q is %s; nothing was written", h.Name, why)
		}
		if rel == "" {
			continue
		}
		it := tarExtractItem{h: h, rel: rel}
		switch h.Typeflag {
		case tar.TypeDir, tar.TypeReg, tar.TypeRegA:
		case tar.TypeSymlink, tar.TypeLink:
			target := strings.ReplaceAll(h.Linkname, `\`, "/")
			joined := target
			if h.Typeflag == tar.TypeSymlink && !strings.HasPrefix(target, "/") {
				joined = path.Join(path.Dir(filepath.ToSlash(rel)), target)
			}
			lrel, lwhy := tarSafeRel(joined)
			if lwhy != "" || lrel == "" || strings.HasPrefix(path.Clean(joined), "../") {
				f.Close()
				return exitClassf(10, "archive extract: refused, link %q points outside the destination (%q); nothing was written", h.Name, h.Linkname)
			}
			it.link = lrel
		default:
			f.Close()
			return exitClassf(10, "archive extract: refused, member %q is a device or special file; nothing was written", h.Name)
		}
		folder := filepath.Join(dest, rel)
		if h.Typeflag != tar.TypeDir {
			folder = filepath.Dir(folder)
		}
		if file := inTheWay.file(folder); file != "" {
			f.Close()
			return linkRefusal(10, reasonConflict, "archive extract: %s is a file and the archive has a folder there; nothing was written", file)
		}
		if h.Typeflag != tar.TypeDir {
			if st, serr := os.Lstat(filepath.Join(dest, rel)); serr == nil && st.IsDir() {
				f.Close()
				return linkRefusal(10, reasonConflict, "archive extract: %s is a folder and the archive has a file there; nothing was written", filepath.Join(dest, rel))
			} else if serr == nil && !o.replace {
				f.Close()
				return exitClassf(10, "archive extract: %s already exists (add --replace to overwrite it); nothing was written", filepath.Join(dest, rel))
			}
		}
		if h.Typeflag != tar.TypeDir {
			size := h.Size
			if it.link != "" {
				size = sizes[it.link]
			}
			sizes[rel] = size
			files++
			bytes = min(bytes+min(size, 1<<60), 1<<61)
		}
		items = append(items, it)
	}
	f.Close()
	runData("archive", o.archive)
	runData("out", dest)
	runNumber("entryCount", len(items))
	if gerr := refuseGuardrailPreflight("archive extract", files, bytes, activeGuardrails()); gerr != nil {
		return gerr
	}
	if isDryRun() {
		fmt.Printf("Dry run: would extract %d member(s) from %s to %s\n", len(items), o.archive, dest)
		return nil
	}
	// Pass 2: write.
	f, tr, err = openTarGz(o.archive)
	if err != nil {
		return err
	}
	defer f.Close()
	byName := map[string]tarExtractItem{}
	for _, it := range items {
		byName[it.h.Name] = it
	}
	var links []tarExtractItem
	files = 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("archive extract: %s is damaged: %w", o.archive, err)
		}
		it, ok := byName[h.Name]
		if !ok {
			continue
		}
		out := filepath.Join(dest, it.rel)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := makeFolder(out); err != nil {
				return preRunError(err)
			}
		case tar.TypeSymlink, tar.TypeLink:
			links = append(links, it)
		default:
			if err := makeFolder(filepath.Dir(out)); err != nil {
				return preRunError(err)
			}
			tmp := fsx.PartialName(out)
			tf, err := os.Create(tmp)
			if err != nil {
				return preRunError(err)
			}
			n, cerr := io.Copy(tf, tr)
			clerr := tf.Close()
			if cerr != nil || clerr != nil || n != h.Size {
				os.Remove(tmp)
				return fmt.Errorf("archive extract: %s failed (%d of %d B): %v", h.Name, n, h.Size, cerr)
			}
			err = os.Rename(tmp, out)
			if err != nil && o.replace {
				os.Remove(out) // a read-only file is not replaced by a rename
				err = os.Rename(tmp, out)
			}
			if err != nil {
				os.Remove(tmp)
				return preRunError(err)
			}
			os.Chtimes(out, h.ModTime, h.ModTime)
			files++
		}
	}
	// Links inside the destination: a symlink is made when Windows allows it, else (and for a hard
	// link) the target file is copied.
	for _, it := range links {
		out := filepath.Join(dest, it.rel)
		src := filepath.Join(dest, it.link)
		if o.replace {
			os.Remove(out)
		}
		if err := makeFolder(filepath.Dir(out)); err != nil {
			return preRunError(err)
		}
		if it.h.Typeflag == tar.TypeSymlink && os.Symlink(filepath.FromSlash(it.h.Linkname), out) == nil {
			continue
		}
		if err := copyPlainFile(src, out); err != nil {
			return fmt.Errorf("archive extract: link %s -> %s could not be restored: %w", it.h.Name, it.h.Linkname, err)
		}
	}
	runNumber("fileCount", files)
	fmt.Printf("Extracted %d member(s) from %s to %s\n", len(items), o.archive, dest)
	return nil
}

func copyPlainFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
