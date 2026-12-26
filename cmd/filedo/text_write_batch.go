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
)

// The batch form of write-text (FILEDO-1488):
//
//	filedo write-text --writes-from <manifest> [--replace] [--encoding <name>] [--bom]
//	                  [--max-bytes <size>] [--retry-locked <duration>] [--json]
//
// The manifest is UTF-8 JSON Lines, {"path": .., "text": ..} or
// {"path": .., "base64": ..}. Every item is checked before the first write;
// each file is then written atomically, and there is no rollback.

type writeBatchItem struct {
	line    int
	abs     string
	payload []byte
}

// writeBatchFile is one entry of data.files.
type writeBatchFile struct {
	Path         string `json:"path"`
	BytesWritten *int64 `json:"bytesWritten,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	Created      *bool  `json:"created,omitempty"`
	Replaced     *bool  `json:"replaced,omitempty"`
	Error        string `json:"error,omitempty"`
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

// parseWriteManifestLine reads one item and returns its path, its content and
// whether the content is base64.
func parseWriteManifestLine(line []byte) (path, content string, isBase64 bool, err error) {
	var fields map[string]*string
	if err := json.Unmarshal(line, &fields); err != nil {
		return "", "", false, fmt.Errorf("not one JSON object with string values: %v", err)
	}
	for key, value := range fields {
		if key != "path" && key != "text" && key != "base64" {
			return "", "", false, fmt.Errorf("unknown key %q", key)
		}
		if value == nil {
			return "", "", false, fmt.Errorf("key %q is null", key)
		}
	}
	p, text, b64 := fields["path"], fields["text"], fields["base64"]
	switch {
	case p == nil:
		return "", "", false, errors.New(`key "path" is missing`)
	case (text == nil) == (b64 == nil):
		return "", "", false, errors.New(`give exactly one of "text" and "base64"`)
	case b64 != nil:
		return *p, *b64, true, nil
	}
	return *p, *text, false, nil
}

// prepareWriteBatch checks every item and decodes its bytes; it writes nothing.
func prepareWriteBatch(o *writeTextOpts, manifest []byte, maxBytes int64) ([]writeBatchItem, error) {
	var items []writeBatchItem
	seen := map[string]int{}
	var total int64

	for n, line := range bytes.Split(manifest, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		number := n + 1
		rawPath, content, isBase64, err := parseWriteManifestLine(line)
		if err != nil {
			return nil, &jsonRefusalError{code: 10, reason: reasonBadArgument,
				err: fmt.Errorf("write-text refused manifest line %d: %w", number, err)}
		}
		refuse := func(err error) error {
			runItem("refused", rawPath, err.Error())
			return fmt.Errorf("write-text: manifest line %d (%s): %w", number, rawPath, err)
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
		if _, err := validateWriteTextTarget(rawPath, abs, o.replace); err != nil {
			return nil, refuse(err)
		}

		parent := filepath.Dir(abs)
		if canon, rerr := resolvedPath(parent); rerr == nil {
			parent = canon
		}
		key := strings.ToUpper(filepath.Join(parent, filepath.Base(abs)))
		if first, ok := seen[key]; ok {
			return nil, refuse(&jsonRefusalError{code: 10, reason: reasonConflict,
				err: fmt.Errorf("the same target as line %d", first)})
		}
		seen[key] = number

		itemOpts := *o
		itemOpts.base64 = isBase64
		payload, err := itemOpts.bytesToWrite([]byte(content))
		if err != nil {
			return nil, refuse(err)
		}
		if total += int64(len(payload)); total > maxBytes {
			return nil, refuse(&jsonRefusalError{code: 10, reason: reasonFileTooLarge,
				err: fmt.Errorf("the content of the manifest exceeds maximum limit %s", formatBytesInt64(maxBytes))})
		}
		items = append(items, writeBatchItem{line: number, abs: abs, payload: payload})
	}

	if len(items) == 0 {
		return nil, &jsonRefusalError{code: 10, reason: reasonBadArgument,
			err: errors.New("write-text: the manifest has no items")}
	}
	return items, nil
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

	runStep("write", fmt.Sprintf("Writing %d files", len(items)))
	files := make([]writeBatchFile, 0, len(items))
	var total int64
	// report is called on every way out, so a partly done run names its files.
	report := func(written int) {
		runUndo(false, "none", 0)
		runNumber("files", int64(written))
		runNumber("bytesWritten", total)
		runData("files", files)
	}

	for i, item := range items {
		if inspectStopped() {
			report(i)
			return errRunStopped
		}
		_, serr := os.Lstat(item.abs)
		existed := serr == nil
		if werr := writeTextAtomic(item.abs, item.payload, o.replace); werr != nil {
			files = append(files, writeBatchFile{Path: item.abs, Error: redactCredentialText(werr.Error())})
			runItem("failed", item.abs, werr.Error())
			report(i)
			return fmt.Errorf("write-text: manifest line %d (%s), after %d of %d files: %w",
				item.line, item.abs, i, len(items), werr)
		}
		sum := sha256.Sum256(item.payload)
		size, created, replaced := int64(len(item.payload)), !existed, existed
		total += size
		files = append(files, writeBatchFile{Path: item.abs, BytesWritten: &size,
			SHA256: hex.EncodeToString(sum[:]), Created: &created, Replaced: &replaced})
		fmt.Printf("Wrote %d bytes to %s\n", size, item.abs)
	}

	report(len(items))
	return nil
}
