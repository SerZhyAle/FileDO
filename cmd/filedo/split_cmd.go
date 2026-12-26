//go:build windows

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"filedo/fsx"
)

// `filedo split <file>` cuts one file into numbered parts and writes a checksum
// list beside them; `filedo combine <first part or list>` puts the parts
// together again (FILEDO-1073). Neither replaces a file, and neither deletes
// the original or the parts. Every output is written under a temporary name and
// gets its own only when all of them are complete.

const (
	splitUsage   = "filedo split <file> [<folder>] --size <fat32|dvd|100MB|2GB|..> [--no-checksum] [--verified] [--dry-run] [--no-undo] [--json]"
	combineUsage = "filedo combine <first part or checksum list> [<folder or file>] [--verified] [--dry-run] [--no-undo] [--json]"

	// partsListSuffix does not collide with an ordinary <name>.sha256 list of
	// the original file.
	partsListSuffix = ".parts.sha256"
	partsListMark   = "# filedo split 1"

	splitMinDigits = 3
	splitMaxDigits = 6
	splitMaxParts  = 9999
)

// splitPresets are the part sizes with a name. fat32 stays under the 4 GB limit
// of one file, dvd fits one single-layer disc with its file system.
var splitPresets = map[string]int64{
	"fat32": 4095 << 20,
	"dvd":   4480 << 20,
}

type splitOptions struct {
	source     string
	dest       string
	size       int64
	noChecksum bool
	permanent  bool
}

// partFile is one part: its name, its size and the checksum it has or must have.
type partFile struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
	Hash      string `json:"hash,omitempty"`
}

// parsePartArgs takes the words split and combine share: one path, an optional
// second one, and the undo switch. option handles the verb's own options and
// says how many words it took (0 - not one of its options).
func parsePartArgs(verb, usage, supported string, args []string, option func(args []string) (int, error)) (paths []string, permanent bool, err error) {
	plain := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if plain {
			paths = append(paths, arg)
			continue
		}
		switch strings.ToLower(arg) {
		case "--":
			plain = true
			continue
		case "--permanent", "--no-undo":
			permanent = true
			continue
		case "nohist", "no_history":
			continue
		}
		if option != nil {
			n, oerr := option(args[i:])
			if oerr != nil {
				return nil, false, oerr
			}
			if n > 0 {
				i += n - 1
				continue
			}
		}
		if strings.HasPrefix(arg, "-") {
			if _, serr := os.Lstat(arg); serr != nil {
				return nil, false, exitClassf(10, "unknown option %q for %s (supported: %s)", arg, verb, supported)
			}
		}
		paths = append(paths, arg)
	}
	if len(paths) == 0 || len(paths) > 2 {
		return nil, false, exitClassf(10, "%s takes one file and, if you like, where to write: %s", verb, usage)
	}
	return paths, permanent, nil
}

func parsePartSize(raw string) (int64, error) {
	if n, ok := splitPresets[strings.ToLower(strings.TrimSpace(raw))]; ok {
		return n, nil
	}
	n, err := parseByteSize(raw)
	if err != nil {
		return 0, exitClassf(10, "split: %q is not a part size (fat32, dvd, or a size such as 100MB or 2GB)", raw)
	}
	if n < 1 {
		return 0, exitClassf(10, "split: the part size must be at least 1 byte")
	}
	return n, nil
}

func parseSplitArgs(args []string) (splitOptions, error) {
	var o splitOptions
	paths, permanent, err := parsePartArgs("split", splitUsage, "--size, --no-checksum, --verified, --dry-run, --permanent, --no-undo, --json", args,
		func(rest []string) (int, error) {
			word, value, joined := strings.Cut(rest[0], "=")
			switch strings.ToLower(word) {
			case "--no-checksum":
				if joined {
					return 0, nil
				}
				o.noChecksum = true
				return 1, nil
			case "--size":
				took := 1
				if !joined {
					if len(rest) < 2 {
						return 0, exitClassf(10, "split: --size needs a value (fat32, dvd, or a size such as 100MB or 2GB)")
					}
					value, took = rest[1], 2
				}
				n, serr := parsePartSize(value)
				if serr != nil {
					return 0, serr
				}
				o.size = n
				return took, nil
			}
			return 0, nil
		})
	if err != nil {
		return o, err
	}
	if o.size == 0 {
		return o, exitClassf(10, "split: say how large a part may be with --size: fat32 (for a drive that takes no file over 4 GB), dvd, or a size such as 100MB or 2GB")
	}
	o.source, o.permanent = paths[0], permanent
	if len(paths) == 2 {
		o.dest = paths[1]
	}
	return o, nil
}

func splitPartName(base string, number, digits int) string {
	return fmt.Sprintf("%s.%0*d", base, digits, number)
}

// parsePartName reads `movie.mkv.007` as movie.mkv, 7, 3 digits.
func parsePartName(name string) (base string, number, digits int, ok bool) {
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 {
		return "", 0, 0, false
	}
	tail := name[dot+1:]
	if len(tail) < splitMinDigits || len(tail) > splitMaxDigits {
		return "", 0, 0, false
	}
	for _, c := range tail {
		if c < '0' || c > '9' {
			return "", 0, 0, false
		}
	}
	number, err := strconv.Atoi(tail)
	return name[:dot], number, len(tail), err == nil
}

// planOutputFolder checks a folder split or combine writes to; it may not exist
// yet. need is what will be written, largest the size of the largest file.
func planOutputFolder(verb, dir string, need, largest int64) error {
	at := nearestExistingDirForSpace(dir)
	if at == "" {
		return exitClassf(11, "%s: the drive of %q does not exist", verb, dir)
	}
	if limit := fsMaxFileBytes(capacityVolumeFacts(at).FileSystem); limit > 0 && largest > limit {
		return linkRefusal(10, reasonFileTooLarge, "%s: the drive of %q takes no file over %s, and one of %s would be written",
			verb, dir, formatBytesInt64(limit), formatBytesInt64(largest))
	}
	free, err := fdsecFreeSpaceFor(at)
	if err != nil {
		return preRunError(fmt.Errorf("%s: cannot read the free space of %q: %w", verb, dir, err))
	}
	if free < need {
		return withReason(exitClassf(13, "%s: %q has %s free, %s is needed; nothing was written",
			verb, dir, formatBytesInt64(free), formatBytesInt64(need)), reasonVolumeFull, nil)
	}
	return nil
}

func refuseTakenName(verb, path string) error {
	_, err := os.Lstat(path)
	if err == nil {
		return linkRefusal(10, reasonConflict, "%s: %q exists already and is never replaced; nothing was written", verb, path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return preRunError(fmt.Errorf("%s: cannot access %q: %w", verb, path, err))
	}
	return nil
}

// eachBlock reads r to its end on its own goroutine, so the next block is read
// while use works on this one.
func eachBlock(r io.Reader, use func(b []byte) error) error {
	const inFlight = 3
	type block struct {
		b   []byte
		err error
	}
	size := scaledBufferSize(4<<20, 8<<20, 1<<20)
	free, full, quit := make(chan []byte, inFlight), make(chan block), make(chan struct{})
	ended := make(chan struct{})
	for i := 0; i < inFlight; i++ {
		free <- make([]byte, size)
	}
	go func() {
		defer close(ended)
		for {
			var buf []byte
			select {
			case buf = <-free:
			case <-quit:
				return
			}
			n, err := io.ReadFull(r, buf)
			if err == io.ErrUnexpectedEOF {
				err = io.EOF
			}
			select {
			case full <- block{buf[:n], err}:
			case <-quit:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	// The reader is gone before the caller closes the file under it.
	defer func() { close(quit); <-ended }()
	for {
		b := <-full
		if len(b.b) > 0 {
			if runStopRequested() {
				return errRunStopped
			}
			if err := use(b.b); err != nil {
				return err
			}
		}
		if b.err == io.EOF {
			return nil
		}
		if b.err != nil {
			return b.err
		}
		free <- b.b[:cap(b.b)]
	}
}

// writeHashed writes b and feeds the hashes at the same time; nil ones are left
// out.
func writeHashed(w io.Writer, b []byte, hashes ...hash.Hash) error {
	done := make(chan struct{}, len(hashes))
	started := 0
	for _, h := range hashes {
		if h == nil {
			continue
		}
		started++
		go func(h hash.Hash) { h.Write(b); done <- struct{}{} }(h)
	}
	_, err := w.Write(b)
	for ; started > 0; started-- {
		<-done
	}
	return err
}

// outputSet is the files one run makes: all of them get their names together,
// or none does.
type outputSet struct {
	verb    string
	files   []*fsx.PartialFile
	paths   []string
	created []string // folders this run made, top down
	done    int
}

func (o *outputSet) makeFolder(dir string) error {
	missing := missingDirsTopDown(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	o.created = missing
	return nil
}

func (o *outputSet) create(path string) (*fsx.PartialFile, error) {
	f, err := fsx.CreatePartial(path)
	if err != nil {
		return nil, err
	}
	o.files, o.paths = append(o.files, f), append(o.paths, path)
	return f, nil
}

// publish gives the closed files their names. A name taken meanwhile is not
// replaced, and then the names given so far are taken back.
func (o *outputSet) publish(modTime time.Time) error {
	for i, f := range o.files {
		if err := f.CommitWithRetry(modTime, false, nil, func(rename func() error) error {
			return withLockRetry(nil, o.paths[i], rename)
		}); err != nil {
			if errors.Is(err, os.ErrExist) {
				return linkRefusal(10, reasonConflict, "%s: %q appeared meanwhile and is never replaced; nothing was left behind", o.verb, o.paths[i])
			}
			return err
		}
		o.done++
	}
	return nil
}

// discard removes everything this run made; harmless after a full publish that
// the caller marked with keep.
func (o *outputSet) discard() {
	for _, f := range o.files {
		f.Abort()
	}
	for _, p := range o.paths[:o.done] {
		_ = os.Remove(p)
	}
	for i := len(o.created) - 1; i >= 0; i-- {
		_ = os.Remove(o.created[i]) // only an empty folder goes
	}
}

// record writes the undo run of a finished set.
func (o *outputSet) record(source string, permanent bool, sizes []int64, hashes []string) {
	if permanent {
		runData("undoable", false)
		runData("storage", "none")
		runUndo(false, "none", 0)
		return
	}
	dest := o.paths[0]
	if len(o.paths) > 1 {
		dest = filepath.Dir(dest)
	}
	undo := &copyUndoRecorder{verb: o.verb, summary: source + " -> " + dest, seenDirs: map[string]bool{}, pendingDirs: o.created}
	for i, p := range o.paths {
		modified, sum := time.Time{}, ""
		if info, err := os.Lstat(p); err == nil {
			modified = info.ModTime()
		}
		if sizes[i] <= undoCreateHashLimit {
			sum = hashes[i]
		}
		undo.recordCreatedFileWithHash(source, p, sizes[i], modified, sum)
	}
	undo.finish("completed", int64(len(o.paths)))
}

type splitPlan struct {
	source   string
	base     string
	dir      string
	list     string // "" without a checksum list
	size     int64
	partSize int64
	count    int
	digits   int
	modified time.Time
}

func planSplit(o splitOptions) (splitPlan, error) {
	var p splitPlan
	source, err := normalizeInspectTarget(o.source)
	if err != nil {
		return p, err
	}
	info, err := os.Stat(source)
	if errors.Is(err, os.ErrNotExist) {
		return p, exitClassf(11, "split: file %q does not exist", source)
	} else if err != nil {
		return p, preRunError(fmt.Errorf("split: cannot access %q: %w", source, err))
	}
	if info.IsDir() {
		return p, linkRefusal(10, reasonBadArgument, "split: %q is a folder; pack it first (filedo archive), then split the archive", source)
	}
	if !info.Mode().IsRegular() {
		return p, linkRefusal(10, reasonBadArgument, "split: %q is not an ordinary file", source)
	}
	if info.Size() <= o.size {
		return p, linkRefusal(10, reasonBadArgument, "split: %q is %s and fits in one part of %s; there is nothing to split",
			source, formatBytesInt64(info.Size()), formatBytesInt64(o.size))
	}
	if utf16Len(filepath.Base(source)+partsListSuffix) > 255 {
		return p, linkRefusal(10, reasonBadArgument, "split: the name of %q is too long: with the ending %s of the parts list it has more than 255 characters - rename the file first",
			source, partsListSuffix)
	}
	count := (info.Size() + o.size - 1) / o.size
	if count > splitMaxParts {
		return p, linkRefusal(10, reasonBadArgument, "split: parts of %s would make %d files; at most %d are made - choose a larger --size",
			formatBytesInt64(o.size), count, splitMaxParts)
	}
	dir := filepath.Dir(source)
	if o.dest != "" {
		if dir, err = normalizeInspectTarget(o.dest); err != nil {
			return p, err
		}
		if di, serr := os.Stat(dir); serr == nil && !di.IsDir() {
			return p, linkRefusal(10, reasonConflict, "split: %q is a file; name a folder for the parts", dir)
		}
	}
	p = splitPlan{
		source: source, base: filepath.Base(source), dir: dir, size: info.Size(), partSize: o.size,
		count: int(count), digits: max(splitMinDigits, len(strconv.FormatInt(count, 10))), modified: info.ModTime(),
	}
	for i := 1; i <= p.count; i++ {
		if err := refuseTakenName("split", p.part(i)); err != nil {
			return p, err
		}
	}
	if !o.noChecksum {
		p.list = filepath.Join(dir, p.base+partsListSuffix)
		if err := refuseTakenName("split", p.list); err != nil {
			return p, err
		}
	}
	return p, planOutputFolder("split", dir, p.size, p.partSize)
}

func (p splitPlan) part(number int) string {
	return filepath.Join(p.dir, splitPartName(p.base, number, p.digits))
}

// partsList is the checksum list: the parts as ordinary lines, so any tool that
// checks a .sha256 file checks them, and the whole file in comment lines such a
// tool passes over.
func (p splitPlan) partsList(parts []partFile, whole string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n# name: %s\n# size: %d\n# part-size: %d\n# modified: %s\n# sha256: %s\n",
		partsListMark, p.base, p.size, p.partSize, p.modified.UTC().Format(time.RFC3339Nano), whole)
	for _, part := range parts {
		fmt.Fprintf(&b, "%s  %s\n", part.Hash, part.Name)
	}
	return b.String()
}

func runSplit(p splitPlan, permanent bool) (parts []partFile, whole string, err error) {
	in, err := inspectOpen(p.source)
	if err != nil {
		return nil, "", preRunError(fmt.Errorf("split: cannot open %q: %w", p.source, err))
	}
	defer in.Close()

	out := &outputSet{verb: "split"}
	defer func() {
		if err != nil {
			out.discard()
		}
	}()
	if err = out.makeFolder(p.dir); err != nil {
		return nil, "", err
	}

	hashing := p.list != ""
	var wholeHash, partHash hash.Hash
	if hashing {
		wholeHash, _ = newHasher("sha256")
	}
	progress := startJobProgress("Splitting", int64(p.count), p.size)
	var file *fsx.PartialFile
	var left, done int64
	closePart := func() error {
		sum := ""
		if partHash != nil {
			sum = hex.EncodeToString(partHash.Sum(nil))
		}
		name, size := filepath.Base(out.paths[len(out.paths)-1]), p.partSize-left
		if err := file.SyncAndClose(p.modified); err != nil {
			return err
		}
		if isVerifiedMode() {
			if err := verifyWrittenFileHex(context.Background(), file.PartialPath(), sum, size); err != nil {
				return err
			}
		}
		parts = append(parts, partFile{Name: name, SizeBytes: size, Hash: sum})
		file = nil
		return nil
	}
	err = eachBlock(in, func(b []byte) error {
		if done+int64(len(b)) > p.size {
			return errSplitSourceChanged
		}
		for len(b) > 0 {
			if file == nil {
				var cerr error
				if file, cerr = out.create(p.part(len(parts) + 1)); cerr != nil {
					return cerr
				}
				left = p.partSize
				if hashing || isVerifiedMode() {
					partHash, _ = newHasher("sha256")
				}
			}
			cut := b[:min(int64(len(b)), left)]
			if werr := writeHashed(file, cut, wholeHash, partHash); werr != nil {
				return werr
			}
			b, left, done = b[len(cut):], left-int64(len(cut)), done+int64(len(cut))
			if left == 0 {
				if cerr := closePart(); cerr != nil {
					return cerr
				}
			}
			progress.Step(int64(len(parts)), done)
		}
		return nil
	})
	if err == nil && file != nil {
		err = closePart()
	}
	if err == nil {
		if info, serr := os.Stat(p.source); serr != nil || done != p.size || info.Size() != p.size || !info.ModTime().Equal(p.modified) {
			err = errSplitSourceChanged
		}
	}
	if errors.Is(err, errSplitSourceChanged) {
		err = linkRefusal(2, reasonSourceChanged, "split: %q changed while it was being read; the parts were removed", p.source)
	}
	if err != nil {
		return nil, "", err
	}

	sizes, hashes := make([]int64, 0, len(parts)+1), make([]string, 0, len(parts)+1)
	for _, part := range parts {
		sizes, hashes = append(sizes, part.SizeBytes), append(hashes, part.Hash)
	}
	if hashing {
		whole = hex.EncodeToString(wholeHash.Sum(nil))
		text := p.partsList(parts, whole)
		list, lerr := out.create(p.list)
		if lerr == nil {
			_, lerr = list.WriteString(text)
		}
		if lerr == nil {
			lerr = list.SyncAndClose(time.Time{})
		}
		if lerr != nil {
			err = lerr
			return nil, "", err
		}
		sizes, hashes = append(sizes, int64(len(text))), append(hashes, "")
	}
	if err = out.publish(p.modified); err != nil {
		return nil, "", err
	}
	progress.Finish(int64(p.count), p.size)
	out.record(p.source, permanent, sizes, hashes)
	return parts, whole, nil
}

var errSplitSourceChanged = errors.New("the source changed")

func handleSplitCommand(args []string, hl *HistoryLogger) error {
	o, err := parseSplitArgs(args)
	if err != nil {
		usageFailure("split", append([]string{"split"}, args...), "%v", err)
		return err
	}
	hl.SetCommand("split", o.source, "split")
	beginRun(runActs, "split", o.source, append([]string{"split"}, args...))
	if err := validatePlanOutForNonCD("split"); err != nil {
		return err
	}
	restoreModes, err := applyPendingRunModes("split")
	if err != nil {
		return err
	}
	defer restoreModes()

	p, err := planSplit(o)
	if err != nil {
		return err
	}
	runData("source", p.source)
	runData("destination", p.dir)
	runData("totalBytes", p.size)
	runData("partSizeBytes", p.partSize)
	runData("partCount", p.count)
	last := p.size - int64(p.count-1)*p.partSize
	if isDryRun() {
		summary := fmt.Sprintf("Dry run (split): %s would become %d parts of %s, the last %s, in %s; nothing written.",
			p.source, p.count, formatBytesInt64(p.partSize), formatBytesInt64(last), p.dir)
		runData("dryRun", true)
		runData("undoFeasible", !o.permanent)
		runData("summary", summary)
		runSummary(summary)
		fmt.Println(summary)
		return nil
	}
	notef("Splitting %s (%s) into %d parts of %s ..\n", p.source, formatBytesInt64(p.size), p.count, formatBytesInt64(p.partSize))
	parts, whole, err := runSplit(p, o.permanent)
	if err != nil {
		return err
	}
	runData("parts", parts)
	summary := fmt.Sprintf("Split %s into %d parts: %s .. %s in %s", p.base, p.count, parts[0].Name, parts[len(parts)-1].Name, p.dir)
	if p.list != "" {
		runData("sha256", whole)
		runData("checksumList", p.list)
		runArtifact("checksumList", p.list)
		summary += ", with the checksum list " + filepath.Base(p.list)
	}
	runArtifact("destination", p.dir)
	runData("summary", summary)
	runSummary(summary)
	fmt.Println(summary)
	return nil
}

type combinePlan struct {
	dir      string
	base     string
	parts    []partFile // Hash is the expected checksum, "" without a list
	dest     string
	list     string
	algo     string
	whole    string // expected checksum of the whole file, "" when unknown
	size     int64
	modified time.Time
}

// partsHeader reads the comment lines split writes.
func partsHeader(path string) (map[string]string, error) {
	f, err := inspectOpen(path)
	if err != nil {
		return nil, preRunError(fmt.Errorf("cannot open checksum list %q: %w", path, err))
	}
	defer f.Close()
	head, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return nil, err
	}
	facts := map[string]string{}
	lines := strings.Split(strings.TrimPrefix(string(head), "\xef\xbb\xbf"), "\n")
	if strings.TrimRight(lines[0], "\r") != partsListMark {
		return facts, nil
	}
	for _, line := range lines[1:] {
		key, value, ok := strings.Cut(strings.TrimPrefix(strings.TrimRight(line, "\r"), "# "), ": ")
		if !strings.HasPrefix(line, "# ") || !ok {
			break
		}
		facts[key] = value
	}
	return facts, nil
}

// readPartsList fills the plan from a checksum list. base is "" when the list
// itself was given and must name the file.
func (p *combinePlan) readPartsList(list, base string) error {
	rows, algo, err := parseChecksumManifest(list, "sha256", false)
	if err != nil {
		return err
	}
	facts, err := partsHeader(list)
	if err != nil {
		return err
	}
	if base == "" {
		base = facts["name"]
	}
	number := map[string]int{}
	for _, r := range rows {
		b, n, _, ok := parsePartName(r.rel)
		if !ok || strings.Contains(r.rel, "/") || base != "" && !strings.EqualFold(b, base) {
			continue
		}
		if base == "" {
			base = b
		}
		number[r.rel] = n
		p.parts = append(p.parts, partFile{Name: r.rel, Hash: r.hash, SizeBytes: -1})
	}
	if len(p.parts) == 0 {
		return linkRefusal(10, reasonBadArgument, "combine: checksum list %q names no numbered parts (such as movie.mkv.001)", list)
	}
	for _, r := range rows {
		if strings.EqualFold(r.rel, base) {
			p.whole = r.hash
		}
	}
	sort.SliceStable(p.parts, func(i, j int) bool { return number[p.parts[i].Name] < number[p.parts[j].Name] })
	p.base, p.list, p.algo = base, list, algo
	if len(facts) == 0 {
		return nil
	}
	if sum := strings.ToLower(facts["sha256"]); algo == "sha256" && len(sum) == 64 && isHexString(sum) {
		p.whole = sum
	}
	if t, terr := time.Parse(time.RFC3339Nano, facts["modified"]); terr == nil {
		p.modified = t
	}
	size, serr := strconv.ParseInt(facts["size"], 10, 64)
	part, perr := strconv.ParseInt(facts["part-size"], 10, 64)
	if serr == nil && perr == nil && part > 0 && size > 0 && (size-1)/part+1 == int64(len(p.parts)) {
		for i := range p.parts {
			p.parts[i].SizeBytes = min(part, size-int64(i)*part)
		}
	}
	return nil
}

// findParts lists the parts beside the given one, when no checksum list names
// them.
func (p *combinePlan) findParts(given string, digits int) error {
	entries, err := os.ReadDir(p.dir)
	if err != nil {
		return preRunError(fmt.Errorf("combine: cannot list %q: %w", p.dir, err))
	}
	found, highest := map[int]string{}, 0
	for _, e := range entries {
		b, n, d, ok := parsePartName(e.Name())
		if !ok || e.IsDir() || !strings.EqualFold(b, p.base) || d < digits || d > digits && e.Name()[len(b)+1] == '0' {
			continue
		}
		found[n], highest = e.Name(), max(highest, n)
	}
	first := 1
	if _, ok := found[0]; ok {
		first = 0
	}
	var missing []string
	for n := first; n <= highest; n++ {
		if name, ok := found[n]; ok {
			p.parts = append(p.parts, partFile{Name: name, SizeBytes: -1})
		} else if len(missing) < maxNamedParts+1 {
			missing = append(missing, splitPartName(p.base, n, digits))
		}
	}
	if len(missing) > 0 {
		return missingPartsError(p.dir, missing)
	}
	if len(p.parts) < 2 {
		return exitClassf(11, "combine: only one part is in %q: %s; put the other parts beside it", p.dir, given)
	}
	return nil
}

const maxNamedParts = 5

func missingPartsError(dir string, missing []string) error {
	word, tail := "a part is", ""
	if len(missing) > 1 {
		word = "parts are"
	}
	if len(missing) > maxNamedParts {
		missing, tail = missing[:maxNamedParts], " and more"
	}
	return exitClassf(11, "combine: %s missing in %q: %s%s; nothing was written", word, dir, strings.Join(missing, ", "), tail)
}

func damagedPartError(name, what string, details map[string]interface{}) error {
	details["path"] = name
	return recordedDefect("checksum-mismatch", fmt.Sprintf("combine: part %s is damaged or incomplete: %s; no file was left behind", name, what), details)
}

func planCombine(source, dest string) (combinePlan, error) {
	var p combinePlan
	given, err := normalizeInspectTarget(source)
	if err != nil {
		return p, err
	}
	info, err := os.Stat(given)
	if errors.Is(err, os.ErrNotExist) {
		return p, exitClassf(11, "combine: %q does not exist", given)
	} else if err != nil {
		return p, preRunError(fmt.Errorf("combine: cannot access %q: %w", given, err))
	}
	if info.IsDir() {
		return p, linkRefusal(10, reasonBadArgument, "combine: %q is a folder; name the first part (such as movie.mkv.001) or the checksum list", given)
	}
	p.dir = filepath.Dir(given)
	if base, _, digits, ok := parsePartName(filepath.Base(given)); ok {
		p.base = base
		list := filepath.Join(p.dir, base+partsListSuffix)
		if _, serr := os.Stat(list); serr == nil {
			err = p.readPartsList(list, base)
		} else {
			err = p.findParts(filepath.Base(given), digits)
		}
	} else if info.Size() > 4<<20 {
		err = linkRefusal(10, reasonBadArgument, "combine: %q is neither a numbered part (such as movie.mkv.001) nor a checksum list", given)
	} else {
		err = p.readPartsList(given, "")
	}
	if err != nil {
		return p, err
	}
	if p.base == "" || p.base != filepath.Base(p.base) || strings.ContainsAny(p.base, `/\:*?"<>|`) || p.base == "." || p.base == ".." {
		return p, linkRefusal(10, reasonBadArgument, "combine: the checksum list gives %q as the name of the file; that is not a file name", p.base)
	}

	var missing []string
	for i := range p.parts {
		part := &p.parts[i]
		pi, serr := os.Stat(filepath.Join(p.dir, part.Name))
		if errors.Is(serr, os.ErrNotExist) {
			missing = append(missing, part.Name)
			continue
		} else if serr != nil {
			return p, preRunError(fmt.Errorf("combine: cannot access part %q: %w", part.Name, serr))
		}
		if part.SizeBytes >= 0 && pi.Size() != part.SizeBytes && len(missing) == 0 {
			return p, damagedPartError(part.Name, fmt.Sprintf("it has %d bytes, the checksum list says %d", pi.Size(), part.SizeBytes),
				map[string]interface{}{"expectedSize": part.SizeBytes, "actualSize": pi.Size()})
		}
		part.SizeBytes = pi.Size()
		if p.size > math.MaxInt64-part.SizeBytes {
			return p, exitClassf(10, "combine: the parts are too large together")
		}
		p.size += part.SizeBytes
	}
	if len(missing) > 0 {
		return p, missingPartsError(p.dir, missing)
	}

	p.dest = filepath.Join(p.dir, p.base)
	if dest != "" {
		if p.dest, err = normalizeInspectTarget(dest); err != nil {
			return p, err
		}
		di, serr := os.Stat(p.dest)
		// `combine movie.mkv.001 D:\Films` means a folder, whether it is there
		// or not: nobody asks for a film without its extension.
		bare := serr != nil && filepath.Ext(p.dest) == "" && filepath.Ext(p.base) != ""
		if serr == nil && di.IsDir() || bare || strings.HasSuffix(dest, `\`) || strings.HasSuffix(dest, "/") {
			p.dest = filepath.Join(p.dest, p.base)
		}
	}
	if err := refuseTakenName("combine", p.dest); err != nil {
		return p, err
	}
	return p, planOutputFolder("combine", filepath.Dir(p.dest), p.size, p.size)
}

func runCombine(p combinePlan, source string, permanent bool) (sum string, err error) {
	out := &outputSet{verb: "combine"}
	defer func() {
		if err != nil {
			out.discard()
		}
	}()
	if err = out.makeFolder(filepath.Dir(p.dest)); err != nil {
		return "", err
	}
	file, err := out.create(p.dest)
	if err != nil {
		return "", err
	}
	algo := p.algo
	if algo == "" {
		algo = "sha256"
	}
	whole, err := newHasher(algo)
	if err != nil {
		return "", err
	}
	// The read-back of --verified compares SHA-256, whatever the list has.
	var readBack hash.Hash
	if isVerifiedMode() && algo != "sha256" {
		readBack, _ = newHasher("sha256")
	}
	progress := startJobProgress("Combining", int64(len(p.parts)), p.size)
	var done int64
	for i, part := range p.parts {
		var h hash.Hash
		if part.Hash != "" {
			h, _ = newHasher(algo)
		}
		before := done
		in, oerr := inspectOpen(filepath.Join(p.dir, part.Name))
		if oerr != nil {
			err = fmt.Errorf("combine: cannot open part %s: %w", part.Name, oerr)
			return "", err
		}
		err = eachBlock(in, func(b []byte) error {
			if werr := writeHashed(file, b, whole, h, readBack); werr != nil {
				return werr
			}
			done += int64(len(b))
			progress.Step(int64(i), done)
			return nil
		})
		in.Close()
		if err != nil {
			if !errors.Is(err, errRunStopped) {
				err = fmt.Errorf("combine: part %s: %w", part.Name, err)
			}
			return "", err
		}
		if h != nil {
			if actual := formatHashHex(algo, hex.EncodeToString(h.Sum(nil))); !strings.EqualFold(actual, part.Hash) {
				err = damagedPartError(part.Name, "its checksum differs from the list", map[string]interface{}{"algorithm": algo, "expected": part.Hash, "actual": actual})
				return "", err
			}
		}
		if done-before != part.SizeBytes {
			err = linkRefusal(2, reasonSourceChanged, "combine: part %s changed while it was being read; no file was left behind", part.Name)
			return "", err
		}
	}
	sum = formatHashHex(algo, hex.EncodeToString(whole.Sum(nil)))
	if p.whole != "" && !strings.EqualFold(sum, p.whole) {
		err = recordedDefect("checksum-mismatch",
			fmt.Sprintf("combine: every part was read, but %s differs from the original file the checksum list describes; no file was left behind", p.base),
			map[string]interface{}{"path": p.base, "algorithm": algo, "expected": p.whole, "actual": sum})
		return "", err
	}
	if err = file.SyncAndClose(p.modified); err != nil {
		return "", err
	}
	if isVerifiedMode() {
		if readBack == nil {
			readBack = whole
		}
		if err = verifyWrittenFileHex(context.Background(), file.PartialPath(), hex.EncodeToString(readBack.Sum(nil)), p.size); err != nil {
			return "", err
		}
	}
	if err = out.publish(p.modified); err != nil {
		return "", err
	}
	progress.Finish(int64(len(p.parts)), p.size)
	recorded := ""
	if algo == "sha256" {
		recorded = sum
	}
	out.record(source, permanent, []int64{p.size}, []string{recorded})
	return sum, nil
}

// checked reports whether a list vouches for the whole result.
func (p combinePlan) checked() bool { return p.list != "" }

// oddPart names a part whose size does not fit the others, which only matters
// when no list can tell a cut-off part from a whole one.
func (p combinePlan) oddPart() string {
	for i, part := range p.parts {
		if i < len(p.parts)-1 && part.SizeBytes != p.parts[0].SizeBytes || part.SizeBytes > p.parts[0].SizeBytes {
			return part.Name
		}
	}
	return ""
}

func handleCombineCommand(args []string, hl *HistoryLogger) error {
	paths, permanent, err := parsePartArgs("combine", combineUsage, "--verified, --dry-run, --permanent, --no-undo, --json", args, nil)
	if err != nil {
		usageFailure("combine", append([]string{"combine"}, args...), "%v", err)
		return err
	}
	hl.SetCommand("combine", paths[0], "combine")
	beginRun(runActs, "combine", paths[0], append([]string{"combine"}, args...))
	if err := validatePlanOutForNonCD("combine"); err != nil {
		return err
	}
	restoreModes, err := applyPendingRunModes("combine")
	if err != nil {
		return err
	}
	defer restoreModes()

	dest := ""
	if len(paths) == 2 {
		dest = paths[1]
	}
	p, err := planCombine(paths[0], dest)
	if err != nil {
		return err
	}
	runData("source", p.dir)
	runData("destination", p.dest)
	runData("totalBytes", p.size)
	runData("partCount", len(p.parts))
	runData("checkedAgainstList", p.checked())
	if p.list != "" {
		runData("checksumList", p.list)
	}
	names := make([]string, len(p.parts))
	for i, part := range p.parts {
		names[i] = part.Name
	}
	runData("parts", names)
	warning := ""
	if !p.checked() {
		warning = "no checksum list lies beside the parts, so a missing last part or a damaged one cannot be noticed"
		if odd := p.oddPart(); odd != "" {
			warning = fmt.Sprintf("part %s has another size than the first one, and no checksum list tells whether it is whole", odd)
		}
		runData("warning", warning)
	}
	if isDryRun() {
		summary := fmt.Sprintf("Dry run (combine): %d parts, %s .. %s, would become %s (%s); nothing written.",
			len(p.parts), names[0], names[len(names)-1], p.dest, formatBytesInt64(p.size))
		runData("dryRun", true)
		runData("undoFeasible", !permanent)
		runData("summary", summary)
		runSummary(summary)
		fmt.Println(summary)
		if warning != "" {
			fmt.Println("Note: " + warning + ".")
		}
		return nil
	}
	notef("Combining %d parts (%s) into %s ..\n", len(p.parts), formatBytesInt64(p.size), p.dest)
	sum, err := runCombine(p, filepath.Join(p.dir, names[0]), permanent)
	if err != nil {
		return err
	}
	algo := p.algo
	if algo == "" {
		algo = "sha256"
	}
	runData(algo, sum)
	summary := fmt.Sprintf("Combined %d parts into %s (%s)", len(p.parts), p.dest, formatBytesInt64(p.size))
	if p.checked() {
		summary += ", checked against " + filepath.Base(p.list)
	}
	runArtifact("destination", p.dest)
	runData("summary", summary)
	runSummary(summary)
	fmt.Println(summary)
	if warning != "" {
		fmt.Println("Note: " + warning + ".")
	}
	return nil
}
