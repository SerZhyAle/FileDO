//go:build windows

package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The other forms of write-text (FILEDO-1158, FILEDO-1166):
//
//	--append                 adds to the end of a file, or makes it
//	--at <N> [--truncate]    writes over the bytes from N on; N < 0 counts from the end
//	--encoding, --bom        text in another encoding
//	--base64                 the input is base64 of the bytes to write
//	<file>:<stream>          a named stream of a file that is there
//
// They write into the file itself, not beside it: only the plain form can put
// the finished file in place in one step.

// checkForms refuses options that contradict each other.
func (o *writeTextOpts) checkForms() error {
	if err := o.checkSizedForms(); err != nil {
		return err
	}
	switch {
	case o.ifChanged && (o.appendTo || o.hasAt):
		return exitClassf(10, "write-text: --if-changed compares a whole file and cannot be combined with --append or --at")
	case o.createParents && o.hasAt:
		return exitClassf(10, "write-text: --at needs a file that is there and cannot be combined with --create-parents")
	case o.appendTo && (o.replace || o.hasAt):
		return exitClassf(10, "write-text: --append adds to the end and cannot be combined with --replace or --at")
	case o.hasAt && !o.replace:
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, allowOption: "--replace",
			err: errors.New("write-text: --at writes over a part of the file, without undo; confirm with --replace")}
	case o.truncate && !o.hasAt:
		return exitClassf(10, "write-text: --truncate ends the file after what --at <offset> wrote and needs it")
	case o.base64 && (o.encoding != "" || o.bom):
		return exitClassf(10, "write-text: --base64 writes bytes as they are and cannot be combined with --encoding or --bom")
	case o.base64 && o.lineEndings != "":
		return exitClassf(10, "write-text: --base64 writes bytes as they are and cannot be combined with --line-endings")
	case o.bom && o.encoding != "" && !strings.HasPrefix(o.encoding, "utf-"):
		return exitClassf(10, "write-text: %s has no byte order mark", o.encoding)
	case o.bom && o.hasAt:
		return exitClassf(10, "write-text: --bom belongs to the start of a new file and cannot be combined with --at")
	}
	return nil
}

func (o *writeTextOpts) textEncoding() textEncoding {
	enc := textEncoding{Name: o.encoding, BOM: o.bom}
	if enc.Name == "" {
		enc.Name = "utf-8"
	}
	return enc
}

// bytesToWrite turns the input into the bytes of the file.
func (o *writeTextOpts) bytesToWrite(input []byte) ([]byte, error) {
	if o.base64 {
		compact := bytes.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, input)
		out, err := base64.StdEncoding.DecodeString(string(compact))
		if err != nil {
			return nil, &jsonRefusalError{code: 10, reason: reasonBadArgument, err: fmt.Errorf("write-text: the input is not base64: %w", err)}
		}
		return out, nil
	}
	if o.encoding == "ascii" {
		for _, b := range input {
			if b >= utf8.RuneSelf {
				return nil, &jsonRefusalError{code: 10, reason: reasonEncodingRefused,
					err: errors.New("write-text: the text has characters that ascii does not have")}
			}
		}
		return input, nil
	}
	if o.encoding == "" && !o.bom {
		return input, nil
	}
	out, err := encodeTextBytes(string(input), o.textEncoding())
	if err != nil {
		return nil, &jsonRefusalError{code: 10, reason: reasonEncodingRefused, err: fmt.Errorf("write-text: the text has characters that %s does not have", o.textEncoding().Name)}
	}
	return out, nil
}

// splitStream parts <file>:<stream>; stream is "" for a plain file.
func splitStream(abs string) (file, stream string, err error) {
	name := filepath.Base(abs)
	i := strings.IndexByte(name, ':')
	if i < 0 {
		return abs, "", nil
	}
	stream = name[i+1:]
	if i == 0 || stream == "" || strings.ContainsRune(stream, ':') {
		return "", "", exitClassf(10, "write-text: %q is not a file or <file>:<stream>", abs)
	}
	return abs[:len(abs)-len(stream)-1], stream, nil
}

// writeInPlace writes payload into the file or stream itself and returns the
// size it then has and whether it was there before.
func (o *writeTextOpts) writeInPlace(abs string, payload []byte) (size int64, existed bool, err error) {
	return o.writeInPlaceWith(abs, payload, func(fn func() error) error {
		return withLockRetry(inspectContext(), abs, fn)
	}, func() {})
}

// writeInPlaceWith is writeInPlace without the state of a run: run runs the open
// and the write, opened is called when the file is open and so may change.
func (o *writeTextOpts) writeInPlaceWith(abs string, payload []byte, run func(func() error) error, opened func()) (size int64, existed bool, err error) {
	flags := os.O_RDWR
	switch {
	case o.appendTo:
		flags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	case !o.hasAt: // a stream as a whole
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	if info, serr := os.Stat(abs); serr == nil {
		existed = true
		if o.appendTo && info.Size() > 0 {
			if payload, err = o.fitToFile(abs, payload); err != nil {
				return 0, true, err
			}
		}
		if !o.appendTo && !o.replace {
			return 0, true, &jsonRefusalError{code: 10, reason: reasonConflict, allowOption: "--replace",
				err: fmt.Errorf("write-text refused %q: it already exists (pass --replace to overwrite)", abs)}
		}
	} else if o.hasAt {
		return 0, false, preRunError(fmt.Errorf("write-text: --at needs a file that is there: %w", serr))
	}
	err = run(func() error {
		f, oerr := os.OpenFile(abs, flags, 0o644)
		if oerr != nil {
			return oerr
		}
		opened()
		size, oerr = o.writeOpen(f, payload)
		return errors.Join(oerr, f.Close())
	})
	return size, existed, err
}

func (o *writeTextOpts) writeOpen(f *os.File, payload []byte) (int64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	end := info.Size() + int64(len(payload))
	if !o.hasAt {
		_, err = f.Write(payload) // one write, so lines of two appending programs do not mix
		return end, err
	}
	at := o.at
	if at < 0 {
		at += info.Size()
	}
	if at < 0 || at > info.Size() {
		return info.Size(), exitClassf(10, "write-text: byte %d is outside the file of %d bytes", o.at, info.Size())
	}
	if _, err = f.WriteAt(payload, at); err != nil {
		return info.Size(), err
	}
	end = max(info.Size(), at+int64(len(payload)))
	if o.truncate {
		end = at + int64(len(payload))
		if err = f.Truncate(end); err != nil {
			return end, err
		}
	}
	if o.noFlush {
		return end, nil
	}
	return end, f.Sync()
}

// fitToFile keeps the added text in the encoding the file says it has, and
// leaves out a second byte order mark.
func (o *writeTextOpts) fitToFile(abs string, payload []byte) ([]byte, error) {
	if o.base64 {
		return payload, nil
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, err
	}
	head := make([]byte, 3)
	n, err := io.ReadFull(f, head)
	f.Close()
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	want := o.textEncoding().Name
	for _, mark := range []struct {
		bytes []byte
		name  string
	}{{[]byte{0xFF, 0xFE}, "utf-16le"}, {[]byte{0xFE, 0xFF}, "utf-16be"}, {[]byte{0xEF, 0xBB, 0xBF}, "utf-8"}} {
		if bytes.HasPrefix(head[:n], mark.bytes) && mark.name != want {
			return nil, &jsonRefusalError{code: 10, reason: reasonEncodingRefused, allowOption: "--encoding " + mark.name,
				err: fmt.Errorf("write-text refused %q: the file is %s and the added text would be %s", abs, mark.name, want)}
		}
	}
	if o.bom {
		mark, _ := encodeTextBytes("", o.textEncoding())
		payload = bytes.TrimPrefix(payload, mark)
	}
	return payload, nil
}
