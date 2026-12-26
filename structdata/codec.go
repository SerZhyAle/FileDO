package structdata

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// FileMeta is what must survive a decode/encode round trip.
type FileMeta struct {
	Encoding        string // utf-8, utf-16le, utf-16be or a legacy codepage name
	BOM             bool
	EOL             string // dominant line ending: "\r\n", "\n", "\r", or "" when there is none
	MixedEOL        bool
	TrailingNewline bool
}

var (
	bomUTF8    = []byte{0xEF, 0xBB, 0xBF}
	bomUTF16LE = []byte{0xFF, 0xFE}
	bomUTF16BE = []byte{0xFE, 0xFF}
)

func resolveEncoding(name string) (string, *charmap.Charmap, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "":
		return "", nil, nil
	case "utf-8", "utf8":
		return "utf-8", nil, nil
	case "utf-16le", "utf16le":
		return "utf-16le", nil, nil
	case "utf-16be", "utf16be":
		return "utf-16be", nil, nil
	case "windows-1251", "cp1251", "win1251":
		return "windows-1251", charmap.Windows1251, nil
	case "windows-1252", "cp1252", "win1252":
		return "windows-1252", charmap.Windows1252, nil
	case "iso-8859-1", "iso8859-1", "latin1":
		return "iso-8859-1", charmap.ISO8859_1, nil
	case "cp866", "ibm866", "866":
		return "cp866", charmap.CodePage866, nil
	case "koi8-r", "koi8r":
		return "koi8-r", charmap.KOI8R, nil
	}
	return "", nil, fmt.Errorf("unsupported encoding %q (supported: utf-8, utf-16le, utf-16be, windows-1251, windows-1252, iso-8859-1, cp866, koi8-r)", name)
}

// DecodeBytes turns file bytes into text. The BOM is removed and recorded, line
// endings stay as they are. A legacy codepage is never guessed: it must be named.
// Input that could not be written back unchanged is refused.
func DecodeBytes(raw []byte, explicitEnc string) (string, FileMeta, error) {
	var meta FileMeta
	enc, cm, err := resolveEncoding(explicitEnc)
	if err != nil {
		return "", meta, err
	}
	found, payload := "", raw
	switch {
	case bytes.HasPrefix(raw, []byte{0xFF, 0xFE, 0, 0}), bytes.HasPrefix(raw, []byte{0, 0, 0xFE, 0xFF}):
		return "", meta, fmt.Errorf("UTF-32 is not supported")
	case bytes.HasPrefix(raw, bomUTF8):
		found, payload = "utf-8", raw[len(bomUTF8):]
	case bytes.HasPrefix(raw, bomUTF16LE):
		found, payload = "utf-16le", raw[len(bomUTF16LE):]
	case bytes.HasPrefix(raw, bomUTF16BE):
		found, payload = "utf-16be", raw[len(bomUTF16BE):]
	}
	if found != "" {
		if enc != "" && enc != found {
			return "", meta, fmt.Errorf("file has a %s byte order mark, encoding %s was requested", found, enc)
		}
		enc, meta.BOM = found, true
	}
	if enc == "" {
		enc = "utf-8"
	}
	meta.Encoding = enc

	var text string
	switch {
	case cm != nil:
		out, err := cm.NewDecoder().Bytes(payload)
		if err != nil {
			return "", meta, fmt.Errorf("decode %s: %w", enc, err)
		}
		if bytes.ContainsRune(out, utf8.RuneError) {
			return "", meta, fmt.Errorf("file has bytes that are undefined in %s", enc)
		}
		text = string(out)
	case enc == "utf-8":
		if !utf8.Valid(payload) {
			return "", meta, fmt.Errorf("file is not valid UTF-8; name its encoding explicitly")
		}
		text = string(payload)
	default:
		if text, err = decodeUTF16(payload, byteOrder(enc)); err != nil {
			return "", meta, err
		}
	}
	meta.EOL, meta.MixedEOL = detectEOL(text)
	meta.TrailingNewline = strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\r")
	return text, meta, nil
}

// EncodeBytes writes text back as described by meta. Line endings are brought to
// meta.EOL unless the file was mixed, and the trailing newline follows
// meta.TrailingNewline.
func EncodeBytes(text string, meta FileMeta) ([]byte, error) {
	enc, cm, err := resolveEncoding(meta.Encoding)
	if err != nil {
		return nil, err
	}
	if meta.EOL != "" && !meta.MixedEOL {
		text = strings.ReplaceAll(text, "\r\n", "\n")
		text = strings.ReplaceAll(text, "\r", "\n")
		text = strings.ReplaceAll(text, "\n", meta.EOL)
	}
	ends := strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\r")
	switch {
	case meta.TrailingNewline && !ends && text != "":
		if meta.EOL == "" {
			text += "\n"
		} else {
			text += meta.EOL
		}
	case !meta.TrailingNewline && ends:
		text = strings.TrimRight(text, "\r\n")
	}

	switch {
	case cm != nil:
		out, err := cm.NewEncoder().Bytes([]byte(text))
		if err != nil {
			return nil, fmt.Errorf("text has characters that %s cannot hold: %w", enc, err)
		}
		return out, nil
	case enc == "utf-16le" || enc == "utf-16be":
		order, bom := byteOrder(enc), bomUTF16LE
		if enc == "utf-16be" {
			bom = bomUTF16BE
		}
		units := utf16.Encode([]rune(text))
		out := make([]byte, 0, len(bom)+2*len(units))
		if meta.BOM {
			out = append(out, bom...)
		}
		var pair [2]byte
		for _, u := range units {
			order.PutUint16(pair[:], u)
			out = append(out, pair[0], pair[1])
		}
		return out, nil
	}
	var out []byte
	if meta.BOM {
		out = append(out, bomUTF8...)
	}
	return append(out, text...), nil
}

func byteOrder(enc string) binary.ByteOrder {
	if enc == "utf-16be" {
		return binary.BigEndian
	}
	return binary.LittleEndian
}

func decodeUTF16(payload []byte, order binary.ByteOrder) (string, error) {
	if len(payload)%2 != 0 {
		return "", fmt.Errorf("UTF-16 file has an odd number of bytes")
	}
	var b strings.Builder
	b.Grow(len(payload) / 2)
	for i := 0; i < len(payload); i += 2 {
		r := rune(order.Uint16(payload[i:]))
		if utf16.IsSurrogate(r) {
			pair := utf8.RuneError
			if i+3 < len(payload) {
				pair = utf16.DecodeRune(r, rune(order.Uint16(payload[i+2:])))
			}
			if pair == utf8.RuneError {
				return "", fmt.Errorf("UTF-16 file has a lone surrogate at byte %d", i)
			}
			r, i = pair, i+2
		}
		b.WriteRune(r)
	}
	return b.String(), nil
}

// detectEOL returns the most frequent line ending; a tie goes to CRLF, then LF.
func detectEOL(text string) (string, bool) {
	crlf := strings.Count(text, "\r\n")
	lf := strings.Count(text, "\n") - crlf
	cr := strings.Count(text, "\r") - crlf
	eol, best, kinds := "", 0, 0
	for _, c := range []struct {
		eol string
		n   int
	}{{"\r\n", crlf}, {"\n", lf}, {"\r", cr}} {
		if c.n == 0 {
			continue
		}
		kinds++
		if c.n > best {
			eol, best = c.eol, c.n
		}
	}
	return eol, kinds > 1
}
