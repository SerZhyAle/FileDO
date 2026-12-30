//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"filedo/servwire"
)

// The batch form of write-text (FILEDO-1488, FILEDO-1605):
//
//	filedo write-text --writes-from <manifest> [--replace] [--encoding <name>] [--bom]
//	                  [--create-parents] [--if-changed] [--no-flush] [--line-endings <auto|crlf|lf>]
//	                  [--max-bytes <size>] [--retry-locked <duration>] [--json]
//
// The manifest is UTF-8 JSON Lines, {"path": .., "text": ..} or
// {"path": .., "base64": ..}, with the optional "mode" (replace, create,
// append), "encoding" and "bom"; {"path": .., "kind": "dir"} makes a folder.
// Every item is checked before the first folder or byte is written; each file
// is then written atomically (append writes into the file), and there is no
// rollback.

const (
	writeWritten          = "written"
	writeSkippedUnchanged = "skipped-unchanged"
	writeCreatedDir       = "created-dir"
	writeFailed           = "failed"
)

type writeBatchItem struct {
	line    int
	abs     string
	isDir   bool
	opts    writeTextOpts // of this row
	payload []byte
	missing []string // folders to make first, top down
}

// writeBatchFile is one entry of data.files.
type writeBatchFile struct {
	Path         string `json:"path"`
	Status       string `json:"status"`
	BytesWritten *int64 `json:"bytesWritten,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	Version      string `json:"version,omitempty"`
	Created      *bool  `json:"created,omitempty"`
	Replaced     *bool  `json:"replaced,omitempty"`
	Appended     *bool  `json:"appended,omitempty"`
	Error        string `json:"error,omitempty"`
}

// writeManifestRow is one parsed line of the manifest.
type writeManifestRow struct {
	path, content, mode, encoding, expectVersion string
	isBase64, isDir                              bool
	bom                                          *bool
}

func readWriteManifest(source string) ([]byte, error) {
	var raw []byte
	if source == "-" {
		var err error
		if raw, _, err = readWriteTextPayload(&writeTextOpts{fromStdin: true}, maxWriteTextBytes); err != nil {
			return nil, err
		}
	} else {
		f, err := os.Open(source)
		if err != nil {
			return nil, preRunError(fmt.Errorf("write-text: cannot open the manifest %q: %w", source, err))
		}
		defer f.Close()
		if raw, err = io.ReadAll(io.LimitReader(f, maxWriteTextBytes+1)); err != nil {
			return nil, preRunError(fmt.Errorf("write-text: cannot read the manifest %q: %w", source, err))
		}
		if int64(len(raw)) > maxWriteTextBytes {
			return nil, &jsonRefusalError{code: 10, reason: reasonFileTooLarge,
				err: fmt.Errorf("write-text refused the manifest: exceeds maximum limit %s", formatBytesInt64(maxWriteTextBytes))}
		}
		if !utf8.Valid(raw) {
			return nil, &jsonRefusalError{code: 10, reason: reasonEncodingRefused,
				err: errors.New("write-text refused the manifest: it is not valid UTF-8")}
		}
	}
	return bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), nil
}

// parseWriteManifestLine reads one item and checks that its keys fit together.
func parseWriteManifestLine(line []byte) (row writeManifestRow, err error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(line, &fields); err != nil {
		return row, fmt.Errorf("not one JSON object: %v", err)
	}
	texts := map[string]*string{}
	for key, value := range fields {
		if string(value) == "null" {
			return row, fmt.Errorf("key %q is null", key)
		}
		switch key {
		case "path", "text", "base64", "mode", "kind", "encoding", "expectVersion":
			var s string
			if err := json.Unmarshal(value, &s); err != nil {
				return row, fmt.Errorf("key %q must be a string", key)
			}
			texts[key] = &s
		case "bom":
			var on bool
			if err := json.Unmarshal(value, &on); err != nil {
				return row, errors.New(`key "bom" must be true or false`)
			}
			row.bom = &on
		default:
			return row, fmt.Errorf("unknown key %q", key)
		}
	}
	p, text, b64 := texts["path"], texts["text"], texts["base64"]
	if p == nil {
		return row, errors.New(`key "path" is missing`)
	}
	row.path = *p
	if kind := texts["kind"]; kind != nil {
		switch *kind {
		case "file":
		case "dir":
			if len(fields) != 2 {
				return row, errors.New(`a "dir" item takes only "path" and "kind"`)
			}
			row.isDir = true
			return row, nil
		default:
			return row, errors.New(`key "kind" must be "file" or "dir"`)
		}
	}
	if mode := texts["mode"]; mode != nil {
		switch *mode {
		case "replace", "create", "append":
			row.mode = *mode
		default:
			return row, errors.New(`key "mode" must be "replace", "create" or "append"`)
		}
	}
	switch {
	case (text == nil) == (b64 == nil):
		return row, errors.New(`give exactly one of "text" and "base64"`)
	case b64 != nil:
		if texts["encoding"] != nil || (row.bom != nil && *row.bom) {
			return row, errors.New(`"base64" writes bytes as they are and takes no "encoding" or "bom"`)
		}
		row.content, row.isBase64 = *b64, true
	default:
		row.content = *text
	}
	if enc := texts["encoding"]; enc != nil {
		if row.encoding, err = resolveWriteEncoding(*enc); err != nil {
			return row, err
		}
	}
	if ev := texts["expectVersion"]; ev != nil {
		if row.expectVersion, err = parseExpectVersion(*ev); err != nil {
			return row, err
		}
	}
	return row, nil
}

// prepareWriteBatch checks every item and decodes its bytes; it writes nothing.
func prepareWriteBatch(o *writeTextOpts, manifest []byte, maxBytes int64) ([]writeBatchItem, error) {
	var items []writeBatchItem
	var protection wipeProtection // shared across all rows of this batch
	parents := newWriteParentCache()
	seen := map[string]int{}
	files := map[string]int{}    // upper-cased file targets
	planned := map[string]bool{} // upper-cased folders that "dir" rows make
	var total int64

	for n, line := range bytes.Split(manifest, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		number := n + 1
		row, err := parseWriteManifestLine(line)
		if err != nil {
			return nil, &jsonRefusalError{code: 10, reason: reasonBadArgument,
				err: fmt.Errorf("write-text refused manifest line %d: %w", number, err)}
		}
		rawPath := row.path
		refuse := func(err error) error {
			runItem("refused", rawPath, err.Error())
			return fmt.Errorf("write-text: item on line %d (%s): %w", number, rawPath, err)
		}
		once := func(abs string) error {
			parent := parents.canonicalParent(filepath.Dir(abs))
			key := strings.ToUpper(filepath.Join(parent, filepath.Base(abs)))
			if first, ok := seen[key]; ok {
				return &jsonRefusalError{code: 10, reason: reasonConflict,
					err: fmt.Errorf("the same target as line %d", first)}
			}
			seen[key] = number
			return nil
		}

		if row.isDir {
			abs, err := normalizeMkdirFolder(rawPath)
			if err != nil {
				return nil, refuse(err)
			}
			missing, err := validateMkdirTarget(&protection, rawPath, abs)
			if err != nil {
				return nil, refuse(err)
			}
			if err := once(abs); err != nil {
				return nil, refuse(err)
			}
			if !o.createParents && len(missing) > 1 && !allPlanned(missing[:len(missing)-1], planned) {
				return nil, refuse(withCreateParentsHint(preRunError(fmt.Errorf("write-text: parent folder %q does not exist: %w",
					filepath.Dir(abs), os.ErrNotExist))))
			}
			for _, dir := range missing {
				planned[strings.ToUpper(dir)] = true
			}
			items = append(items, writeBatchItem{line: number, abs: abs, isDir: true, missing: missing})
			continue
		}

		abs, err := normalizeWriteTextTarget(rawPath)
		if err != nil {
			return nil, refuse(err)
		}
		_, stream, err := splitStream(abs)
		if err != nil {
			return nil, refuse(err)
		}
		if stream != "" {
			return nil, refuse(exitClassf(10, "write-text: a stream is not part of --writes-from"))
		}

		itemOpts := *o
		itemOpts.base64 = row.isBase64
		switch row.mode {
		case "replace":
			itemOpts.replace = true
		case "create":
			itemOpts.replace = false
		case "append":
			itemOpts.replace, itemOpts.appendTo = false, true
		}
		if row.encoding != "" {
			itemOpts.encoding = row.encoding
		}
		if row.bom != nil {
			itemOpts.bom = *row.bom
		}
		itemOpts.expectVersion = row.expectVersion
		if itemOpts.appendTo && o.ifChanged {
			return nil, refuse(exitClassf(10, "write-text: --if-changed compares a whole file and cannot be used with mode append"))
		}
		if !row.isBase64 && itemOpts.bom && itemOpts.encoding != "" && !strings.HasPrefix(itemOpts.encoding, "utf-") {
			return nil, refuse(exitClassf(10, "write-text: %s has no byte order mark", itemOpts.encoding))
		}

		var missing []string
		if o.createParents || len(planned) > 0 {
			if missing, err = missingWriteParents(&protection, rawPath, abs); err != nil {
				return nil, refuse(err)
			}
			if !o.createParents && !allPlanned(missing, planned) {
				missing = nil // the check below names the missing parent
			}
		}
		existed := false
		if len(missing) == 0 {
			// --if-changed and expectVersion may inspect an existing file without replace.
			existed, err = validateWriteTextTargetWithCache(&protection, parents, rawPath, abs, itemOpts.replace || itemOpts.appendTo || o.ifChanged || itemOpts.expectVersion != "")
			if err != nil {
				return nil, refuse(withCreateParentsHint(err))
			}
		}
		if err := once(abs); err != nil {
			return nil, refuse(err)
		}
		files[strings.ToUpper(abs)] = number

		input, err := itemOpts.fitLineEndings(abs, []byte(row.content))
		if err != nil {
			return nil, refuse(err)
		}
		payload, err := itemOpts.bytesToWrite(input)
		if err != nil {
			return nil, refuse(err)
		}
		if total += int64(len(payload)); total > maxBytes {
			return nil, refuse(&jsonRefusalError{code: 10, reason: reasonFileTooLarge,
				err: fmt.Errorf("the content of the manifest exceeds maximum limit %s", formatBytesInt64(maxBytes))})
		}
		if existed && itemOpts.appendTo {
			// An encoding that does not fit the file is found before the first write.
			if info, serr := os.Lstat(abs); serr == nil && info.Size() > 0 {
				if _, err := itemOpts.fitToFile(abs, payload); err != nil {
					return nil, refuse(err)
				}
			}
		}
		if existed && o.ifChanged && !itemOpts.replace && !itemOpts.appendTo && itemOpts.expectVersion == "" {
			same, err := sameFileBytes(abs, payload)
			if err != nil {
				return nil, refuse(preRunError(fmt.Errorf("write-text: cannot compare %q: %w", abs, err)))
			}
			if !same {
				return nil, refuse(&jsonRefusalError{code: 10, reason: reasonConflict, allowOption: "--replace",
					err: fmt.Errorf("write-text refused %q: file already exists with other content (pass --replace to overwrite)", abs)})
			}
		}
		items = append(items, writeBatchItem{line: number, abs: abs, opts: itemOpts, payload: payload, missing: missing})
	}

	if len(items) == 0 {
		return nil, &jsonRefusalError{code: 10, reason: reasonBadArgument,
			err: errors.New("write-text: the manifest has no items")}
	}
	// A file of the manifest cannot also be a folder of it.
	for _, item := range items {
		dir := item.abs
		if !item.isDir {
			dir = filepath.Dir(dir)
		}
		for ; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			if line, ok := files[strings.ToUpper(dir)]; ok {
				runItem("refused", item.abs, "a file of the manifest stands where a folder is needed")
				return nil, &jsonRefusalError{code: 10, reason: reasonConflict,
					err: fmt.Errorf("write-text: manifest line %d (%s) needs a folder where line %d writes a file", item.line, item.abs, line)}
			}
		}
	}
	return items, nil
}

func allPlanned(dirs []string, planned map[string]bool) bool {
	for _, dir := range dirs {
		if !planned[strings.ToUpper(dir)] {
			return false
		}
	}
	return true
}

// writeBatchOne writes one checked item and adds the folders it made to made.
func writeBatchOne(o *writeTextOpts, item writeBatchItem, made *[]string) (writeBatchFile, error) {
	entry := writeBatchFile{Path: item.abs}
	before := len(*made)
	if err := createWriteFolders(item.missing, made); err != nil {
		return entry, err
	}
	if item.isDir {
		entry.Status = writeSkippedUnchanged
		if len(*made) > before {
			entry.Status = writeCreatedDir
		}
		return entry, nil
	}

	_, serr := os.Lstat(item.abs)
	existed := serr == nil
	payload := item.payload
	status, size := writeWritten, int64(len(payload))
	appended := item.opts.appendTo && existed
	switch {
	case item.opts.appendTo:
		if info, err := os.Stat(item.abs); err == nil && info.Size() > 0 {
			if payload, err = item.opts.fitToFile(item.abs, payload); err != nil {
				return entry, err
			}
			size = int64(len(payload))
		}
		if _, _, err := item.opts.writeInPlace(item.abs, payload); err != nil {
			return entry, err
		}
	default:
		same := false
		if o.ifChanged && existed {
			var err error
			if same, err = sameFileBytes(item.abs, payload); err != nil {
				return entry, fmt.Errorf("write-text: cannot compare %q: %w", item.abs, err)
			}
		}
		if same {
			status, size = writeSkippedUnchanged, 0
		} else if err := writeTextAtomicMode(item.abs, payload, item.opts.replace, item.opts.noFlush); err != nil {
			return entry, err
		}
	}

	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	created, replaced := !existed, existed && status == writeWritten && !item.opts.appendTo
	entry.Status, entry.BytesWritten, entry.SHA256 = status, &size, hexSum
	if item.opts.appendTo && existed {
		if v, err := fileVersionFromFile(item.abs); err == nil {
			entry.Version = v
		}
	} else {
		entry.Version = fileVersionFromSHA256Hex(hexSum)
	}
	entry.Created, entry.Replaced = &created, &replaced
	if item.opts.appendTo {
		entry.Appended = &appended
	}
	return entry, nil
}

func runWriteTextBatch(o *writeTextOpts, maxBytes int64) error {
	if inspectStopped() {
		fmt.Println("Stopped before starting.")
		return nil
	}
	manifest, err := readWriteManifest(o.writesFrom)
	if err != nil {
		return err
	}
	items, err := prepareWriteBatch(o, manifest, maxBytes)
	if err != nil {
		return err
	}
	filePaths := make([]string, 0, len(items))
	for _, item := range items {
		if !item.isDir {
			filePaths = append(filePaths, item.abs)
		}
	}
	releaseTurns, lerr := acquireEditTurns(inspectContext(), filePaths)
	if lerr != nil {
		return lerr
	}
	defer releaseTurns()

	// Re-verify every guarded target under the edit turns before creating any
	// folder or writing the first file so a stale file aborts the whole batch.
	for _, item := range items {
		if item.isDir || item.opts.expectVersion == "" {
			continue
		}
		if mismatch, verr := checkExpectedFileVersion(item.abs, item.opts.expectVersion); verr != nil {
			if mismatch != nil {
				verr = mismatch.enrichActivity(verr)
				mismatch.recordRunData()
			}
			runItem("refused", item.abs, verr.Error())
			return fmt.Errorf("write-text: item on line %d (%s): %w", item.line, item.abs, verr)
		}
	}
	for _, item := range items {
		if item.isDir || item.opts.expectVersion == "" || item.opts.replace || item.opts.appendTo {
			continue
		}
		if _, serr := os.Lstat(item.abs); serr != nil {
			continue
		}
		if o.ifChanged {
			same, serr := sameFileBytes(item.abs, item.payload)
			if serr != nil {
				return preRunError(fmt.Errorf("write-text: item on line %d (%s): cannot compare %q: %w", item.line, item.abs, item.abs, serr))
			}
			if same {
				continue
			}
			err := &jsonRefusalError{code: 10, reason: reasonConflict, allowOption: "--replace",
				err: fmt.Errorf("write-text refused %q: file already exists with other content (pass --replace to overwrite)", item.abs)}
			runItem("refused", item.abs, err.Error())
			return fmt.Errorf("write-text: item on line %d (%s): %w", item.line, item.abs, err)
		}
		err := &jsonRefusalError{code: 10, reason: reasonConflict, allowOption: "--replace",
			err: fmt.Errorf("write-text refused %q: file already exists (pass --replace to overwrite)", item.abs)}
		runItem("refused", item.abs, err.Error())
		return fmt.Errorf("write-text: item on line %d (%s): %w", item.line, item.abs, err)
	}

	runStep("write", fmt.Sprintf("Writing %d items", len(items)))
	files := make([]writeBatchFile, 0, len(items))
	made := []string{}
	var activityEvents []servwire.FileActivityEvent
	activityRecorded := false
	var total, written, skipped int64
	// report is called on every way out, so a partly done run names its files.
	report := func() {
		if !activityRecorded && len(activityEvents) > 0 {
			activityRecorded = true
			recordFileActivityTouches(activityEvents)
		}
		runUndo(false, "none", 0)
		runNumber("files", written)
		runNumber("skippedFiles", skipped)
		runNumber("createdFolders", int64(len(made)))
		runNumber("bytesWritten", total)
		runData("files", files)
		runData("createdFolders", made)
	}

	for i, item := range items {
		if inspectStopped() {
			report()
			return errRunStopped
		}
		entry, werr := writeBatchOne(o, item, &made)
		if werr != nil {
			entry.Status, entry.Error = writeFailed, redactCredentialText(werr.Error())
			files = append(files, entry)
			runItem("failed", item.abs, werr.Error())
			report()
			return fmt.Errorf("write-text: manifest line %d (%s), after %d of %d items: %w",
				item.line, item.abs, i, len(items), werr)
		}
		files = append(files, entry)
		switch {
		case entry.Status == writeCreatedDir:
			fmt.Printf("Created folder %s\n", item.abs)
		case entry.Status == writeSkippedUnchanged:
			skipped++
			if !item.isDir {
				activityEvents = append(activityEvents, servwire.FileActivityEvent{
					Path:    entry.Path,
					Action:  servwire.FileActivityActionWrite,
					Version: entry.Version,
				})
			}
			fmt.Printf("Unchanged: %s\n", item.abs)
		default:
			written++
			total += *entry.BytesWritten
			if !item.isDir {
				activityEvents = append(activityEvents, servwire.FileActivityEvent{
					Path:    entry.Path,
					Action:  servwire.FileActivityActionWrite,
					Version: entry.Version,
				})
			}
			fmt.Printf("Wrote %d bytes to %s\n", *entry.BytesWritten, item.abs)
		}
	}

	report()
	return nil
}
