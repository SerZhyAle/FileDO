//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

// --- Minimal deterministic RAR5 & RAR4 test archive builders ---

type testRar5Entry struct {
	name        string
	data        []byte
	unpacked    uint64
	unknownSize bool
	isDir       bool
	solid       bool
	encrypted   bool
	compMethod  uint64 // 0 = stored, 1 = compressed (method=1, algo=0)
	hostOS      uint64 // 0 = Windows, 1 = Unix
	attrs       uint64
	mtime       time.Time
	linkType    uint64
	linkTarget  string
	linkIsDir   bool
	corruptCRC  bool
	noCRC       bool
}

func appendUvarint(buf *bytes.Buffer, v uint64) {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	buf.Write(tmp[:n])
}

func appendRar5Block(out *bytes.Buffer, htype, flags uint64, data, extra, body []byte) {
	var payload bytes.Buffer
	appendUvarint(&payload, htype)
	appendUvarint(&payload, flags)
	if flags&0x0001 != 0 {
		appendUvarint(&payload, uint64(len(extra)))
	}
	if flags&0x0002 != 0 {
		appendUvarint(&payload, uint64(len(body)))
	}
	payload.Write(data)
	payload.Write(extra)

	var sized bytes.Buffer
	appendUvarint(&sized, uint64(payload.Len()))
	sized.Write(payload.Bytes())

	var crc [4]byte
	binary.LittleEndian.PutUint32(crc[:], crc32.ChecksumIEEE(sized.Bytes()))
	out.Write(crc[:])
	out.Write(sized.Bytes())
	out.Write(body)
}

func encodeRar5Extra(ftype uint64, body []byte) []byte {
	var rec bytes.Buffer
	appendUvarint(&rec, ftype)
	rec.Write(body)
	var out bytes.Buffer
	appendUvarint(&out, uint64(rec.Len()))
	out.Write(rec.Bytes())
	return out.Bytes()
}

func buildRar5Archive(t *testing.T, solidArc, multiVol bool, volNum int, notLast, encHeader bool, entries []testRar5Entry) []byte {
	t.Helper()
	var out bytes.Buffer
	out.Write(rar5Magic[:])

	if encHeader {
		var ed bytes.Buffer
		appendUvarint(&ed, 0) // enc version 0
		appendUvarint(&ed, 0) // no password check
		ed.WriteByte(15)      // kdfCount
		ed.Write(make([]byte, 16))
		appendRar5Block(&out, 4, 0, ed.Bytes(), nil, nil)
	}

	var arcFlags uint64
	var arcData bytes.Buffer
	if multiVol {
		arcFlags |= 0x0001
	}
	if volNum >= 0 {
		arcFlags |= 0x0002
	}
	if solidArc {
		arcFlags |= 0x0004
	}
	appendUvarint(&arcData, arcFlags)
	if volNum >= 0 {
		appendUvarint(&arcData, uint64(volNum))
	}
	appendRar5Block(&out, 1, 0, arcData.Bytes(), nil, nil)

	for _, e := range entries {
		var fflags uint64
		if e.isDir {
			fflags |= 0x0001
		}
		if e.unknownSize {
			fflags |= 0x0008
		}
		if !e.mtime.IsZero() {
			fflags |= 0x0002
		}
		if !e.noCRC {
			fflags |= 0x0004
		}

		unpacked := e.unpacked
		if unpacked == 0 && !e.unknownSize && !e.isDir && e.compMethod == 0 {
			unpacked = uint64(len(e.data))
		}
		var data bytes.Buffer
		appendUvarint(&data, fflags)
		appendUvarint(&data, unpacked)
		appendUvarint(&data, e.attrs)
		if !e.mtime.IsZero() {
			var mt [4]byte
			binary.LittleEndian.PutUint32(mt[:], uint32(e.mtime.Unix()))
			data.Write(mt[:])
		}
		if !e.noCRC {
			sum := crc32.ChecksumIEEE(e.data)
			if e.corruptCRC {
				sum ^= 0xFFFFFFFF
			}
			var cb [4]byte
			binary.LittleEndian.PutUint32(cb[:], sum)
			data.Write(cb[:])
		}
		var compFlags uint64
		if e.solid {
			compFlags |= 0x0040
		}
		compFlags |= (e.compMethod & 0x7) << 7
		appendUvarint(&data, compFlags)
		appendUvarint(&data, e.hostOS)
		appendUvarint(&data, uint64(len(e.name)))
		data.WriteString(e.name)

		var extra bytes.Buffer
		if e.encrypted {
			var crypt bytes.Buffer
			appendUvarint(&crypt, 0) // enc version 0
			appendUvarint(&crypt, 0) // flags
			crypt.WriteByte(15)      // kdfCount
			crypt.Write(make([]byte, 16))
			crypt.Write(make([]byte, 16))
			extra.Write(encodeRar5Extra(1, crypt.Bytes()))
		}
		if e.linkType != 0 {
			var redir bytes.Buffer
			appendUvarint(&redir, e.linkType)
			var rf uint64
			if e.linkIsDir {
				rf |= 0x01
			}
			appendUvarint(&redir, rf)
			appendUvarint(&redir, uint64(len(e.linkTarget)))
			redir.WriteString(e.linkTarget)
			extra.Write(encodeRar5Extra(5, redir.Bytes()))
		}

		var bflags uint64
		if extra.Len() > 0 {
			bflags |= 0x0001
		}
		body := e.data
		if len(body) > 0 {
			bflags |= 0x0002
		}
		appendRar5Block(&out, 2, bflags, data.Bytes(), extra.Bytes(), body)
	}

	var endData bytes.Buffer
	var endFlags uint64
	if notLast {
		endFlags |= 0x0001
	}
	appendUvarint(&endData, endFlags)
	appendRar5Block(&out, 5, 0, endData.Bytes(), nil, nil)
	return out.Bytes()
}

type msbBitWriter struct {
	buf   []byte
	cur   byte
	bits  uint8
	total int
}

func (w *msbBitWriter) writeBits(val uint64, n uint8) {
	for i := int(n) - 1; i >= 0; i-- {
		bit := byte((val >> uint(i)) & 1)
		w.cur = (w.cur << 1) | bit
		w.bits++
		w.total++
		if w.bits == 8 {
			w.buf = append(w.buf, w.cur)
			w.cur = 0
			w.bits = 0
		}
	}
}

func (w *msbBitWriter) bytes() ([]byte, int) {
	b := append([]byte(nil), w.buf...)
	if w.bits > 0 {
		b = append(b, w.cur<<(8-w.bits))
	}
	return b, w.total
}

func wrapRar5CompressedBlock(payload []byte, totalBits int, newTable, lastBlock bool) []byte {
	rem := totalBits % 8
	lastBits := 8
	if rem != 0 {
		lastBits = rem
	}
	blockBytes := (totalBits + 7) / 8
	var byteCount byte
	switch {
	case blockBytes <= 0xFF:
		byteCount = 1
	case blockBytes <= 0xFFFF:
		byteCount = 2
	default:
		byteCount = 3
	}
	flags := byte(lastBits-1) | ((byteCount - 1) << 3)
	if lastBlock {
		flags |= 0x40
	}
	if newTable {
		flags |= 0x80
	}
	hsum := byte(0x5A) ^ flags
	out := make([]byte, 0, 2+int(byteCount)+len(payload))
	out = append(out, flags, 0)
	for i := byte(0); i < byteCount; i++ {
		n := byte((blockBytes >> (i * 8)) & 0xFF)
		hsum ^= n
		out = append(out, n)
	}
	out[1] = hsum
	return append(out, payload...)
}

// encodeRar5RepeatA builds a tiny valid RAR5 compressed stream decoding to
// 1 + repeatCount*4000 bytes of 'A' (when newTable=true) or repeatCount*4000
// bytes of 'A' reusing the preceding solid Huffman table and window (when newTable=false).
func encodeRar5RepeatA(repeatCount int, newTable bool) (compressed, decoded []byte) {
	var bw msbBitWriter
	if newTable {
		// Code-length alphabet (20 nibbles): sym 1 -> len 1 (0), sym 2 -> len 2 (10), sym 19 -> len 2 (11).
		for i := 0; i < 20; i++ {
			switch i {
			case 1:
				bw.writeBits(1, 4)
			case 2, 19:
				bw.writeBits(2, 4)
			default:
				bw.writeBits(0, 4)
			}
		}
		writeZeroRun := func(n int) {
			for n > 0 {
				chunk := min(n, 138)
				bw.writeBits(0b11, 2) // sym 19: 11 + 7-bit extra
				bw.writeBits(uint64(chunk-11), 7)
				n -= chunk
			}
		}
		// main (306): sym 65 ('A', len 1), sym 257 (repeat prev, len 2), sym 305 (slot 43, len 2).
		writeZeroRun(65)
		bw.writeBits(0b0, 1) // main[65] = 1
		writeZeroRun(191)
		bw.writeBits(0b10, 2) // main[257] = 2
		writeZeroRun(47)
		bw.writeBits(0b10, 2) // main[305] = 2
		// offset (64): sym 0 (offset 1, len 1).
		bw.writeBits(0b0, 1) // offset[0] = 1
		writeZeroRun(63)
		// lowoffset (16): all 0.
		writeZeroRun(16)
		// length (44): all 0.
		writeZeroRun(44)

		// Emit literal 'A' (main sym 65 -> 0), then sym 305 (11), extra length bits
		// 414 -> (4|3)<<9 | 414 + 2 = 4000, then offset slot 0 (0 -> offset 1).
		bw.writeBits(0b0, 1)
		bw.writeBits(0b11, 2)
		bw.writeBits(414, 9)
		bw.writeBits(0b0, 1)
		decoded = make([]byte, 4001)
		repeatCount--
	}
	for i := 0; i < repeatCount; i++ {
		bw.writeBits(0b10, 2) // sym 257: repeat (offset=1, length=4000)
	}
	totalLen := len(decoded) + repeatCount*4000
	decoded = bytes.Repeat([]byte{'A'}, totalLen)
	payload, bits := bw.bytes()
	return wrapRar5CompressedBlock(payload, bits, newTable, true), decoded
}

// --- Minimal deterministic RAR4 (v1.5-v4) test archive builder ---

type testRar4Entry struct {
	name      string
	data      []byte
	isDir     bool
	unicode   bool
	encrypted bool
	attrs     uint32
	hostOS    byte // 2 = Windows, 3 = Unix (stored as hostOS-1 in RAR4? rardecode adds +1)
}

func appendRar4Block(out *bytes.Buffer, htype byte, flags uint16, bodyAfterBase, data []byte) {
	hasData := flags&0x8000 != 0
	hdrSize := 7 + len(bodyAfterBase)
	if hasData {
		hdrSize += 4
	}
	var hdr bytes.Buffer
	hdr.WriteByte(htype)
	var u16 [2]byte
	binary.LittleEndian.PutUint16(u16[:], flags)
	hdr.Write(u16[:])
	binary.LittleEndian.PutUint16(u16[:], uint16(hdrSize))
	hdr.Write(u16[:])
	if hasData {
		var u32 [4]byte
		binary.LittleEndian.PutUint32(u32[:], uint32(len(data)))
		hdr.Write(u32[:])
	}
	hdr.Write(bodyAfterBase)
	crc := uint16(crc32.ChecksumIEEE(hdr.Bytes()))
	var cb [2]byte
	binary.LittleEndian.PutUint16(cb[:], crc)
	out.Write(cb[:])
	out.Write(hdr.Bytes())
	if hasData {
		out.Write(data)
	}
}

func encodeRar4UnicodeName(s string) []byte {
	ascii := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] < 0x80 {
			ascii[i] = s[i]
		} else {
			ascii[i] = '_'
		}
	}
	var enc bytes.Buffer
	enc.WriteByte(0) // highByte
	var flags byte
	var group bytes.Buffer
	bitsUsed := 0
	flush := func() {
		if bitsUsed == 0 {
			return
		}
		enc.WriteByte(flags)
		enc.Write(group.Bytes())
		flags = 0
		group.Reset()
		bitsUsed = 0
	}
	for _, r := range s {
		flags <<= 2
		flags |= 2 // literal UTF-16LE unit
		var u [2]byte
		binary.LittleEndian.PutUint16(u[:], uint16(r))
		group.Write(u[:])
		bitsUsed += 2
		if bitsUsed == 8 {
			flush()
		}
	}
	if bitsUsed > 0 {
		flags <<= uint(8 - bitsUsed)
		flush()
	}
	var out bytes.Buffer
	out.Write(ascii)
	out.WriteByte(0)
	out.Write(enc.Bytes())
	return out.Bytes()
}

func buildRar4Archive(multiVol, oldNaming, notLast, encHeader bool, entries []testRar4Entry) []byte {
	var out bytes.Buffer
	out.Write(rar4Magic[:])

	var arcFlags uint16
	if multiVol {
		arcFlags |= 0x0001
	}
	if !oldNaming {
		arcFlags |= 0x0010
	}
	if encHeader {
		arcFlags |= 0x0080
	}
	appendRar4Block(&out, 0x73, arcFlags, make([]byte, 6), nil)
	if encHeader {
		return out.Bytes()
	}

	for _, e := range entries {
		var flags uint16
		if e.isDir {
			flags |= 0x00E0
		}
		if e.encrypted {
			flags |= 0x0004
		}
		nameBytes := []byte(e.name)
		if e.unicode {
			flags |= 0x0200
			nameBytes = encodeRar4UnicodeName(e.name)
		}
		if len(e.data) > 0 {
			flags |= 0x8000
		}
		var b bytes.Buffer
		var u32 [4]byte
		var u16 [2]byte
		binary.LittleEndian.PutUint32(u32[:], uint32(len(e.data)))
		b.Write(u32[:])
		b.WriteByte(e.hostOS)
		binary.LittleEndian.PutUint32(u32[:], crc32.ChecksumIEEE(e.data))
		b.Write(u32[:])
		binary.LittleEndian.PutUint32(u32[:], 0x5A8B4C20) // DOS time
		b.Write(u32[:])
		b.WriteByte(29)   // unpack version
		b.WriteByte(0x30) // stored
		binary.LittleEndian.PutUint16(u16[:], uint16(len(nameBytes)))
		b.Write(u16[:])
		binary.LittleEndian.PutUint32(u32[:], e.attrs)
		b.Write(u32[:])
		b.Write(nameBytes)
		appendRar4Block(&out, 0x74, flags, b.Bytes(), e.data)
	}

	var endFlags uint16
	if notLast {
		endFlags |= 0x0001
	}
	appendRar4Block(&out, 0x7B, endFlags, nil, nil)
	return out.Bytes()
}

func rarTestSHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestArchiveRar5ListInspectExtractAndTest(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	mod := time.Date(2025, 3, 10, 12, 30, 0, 0, time.UTC)
	note := []byte("hello RAR5 world\nline two\n")
	rawBin := []byte{0x00, 0x01, 0xFE, 0xFF, 0x42}
	entries := []testRar5Entry{
		{name: "docs", isDir: true, mtime: mod, hostOS: 0, attrs: 0x10},
		{name: "docs/note.txt", data: note, mtime: mod, hostOS: 0, attrs: 0x20},
		{name: "data/café file.bin", data: rawBin, mtime: mod, hostOS: 0, attrs: 0x20},
	}
	rarPath := filepath.Join(root, "sample.rar")
	if err := os.WriteFile(rarPath, buildRar5Archive(t, false, false, -1, false, false, entries), 0o644); err != nil {
		t.Fatal(err)
	}

	// list --json --hash --read-entry --ignore-case
	ans, raw, code := runJSONDispatch(t, "archive", "list", rarPath, "--hash", "--read-entry", "DOCS/NOTE.TXT", "--ignore-case", "--json")
	if code != 0 {
		t.Fatalf("list code=%d raw=%s", code, raw)
	}
	rows, _ := ans.Data["entries"].([]interface{})
	if len(rows) != 3 {
		t.Fatalf("entry count = %d, want 3; raw=%s", len(rows), raw)
	}
	r1 := rows[1].(map[string]interface{})
	if r1["crc32"] != "" || r1["isLink"] != false || r1["encrypted"] != false || r1["split"] != false {
		t.Fatalf("unexpected row[1]=%v", r1)
	}
	if r1["hash"] != rarTestSHA256(note) || r1["sha256"] != rarTestSHA256(note) {
		t.Fatalf("hash mismatch row[1]=%v", r1)
	}
	if r1["externalAttributes"] != float64(0x20) {
		t.Fatalf("externalAttributes=%v want 32", r1["externalAttributes"])
	}
	files, _ := ans.Data["files"].([]interface{})
	if len(files) != 1 || !strings.Contains(files[0].(map[string]interface{})["text"].(string), "hello RAR5 world") {
		t.Fatalf("read-entry mismatch files=%v", files)
	}

	// extract --text --encoding utf-8 --max-bytes
	ans, raw, code = runJSONDispatch(t, "archive", "extract", rarPath, "--entry", "docs/note.txt", "--text", "--encoding", "utf-8", "--max-bytes", "1024", "--json")
	if code != 0 {
		t.Fatalf("extract --text code=%d raw=%s", code, raw)
	}
	files, _ = ans.Data["files"].([]interface{})
	if got := files[0].(map[string]interface{})["text"].(string); !strings.HasPrefix(got, "hello RAR5 world") {
		t.Fatalf("--text got=%q", got)
	}

	// extract --base64
	ans, raw, code = runJSONDispatch(t, "archive", "extract", rarPath, "--entry", "data/café file.bin", "--base64", "--json")
	if code != 0 {
		t.Fatalf("extract --base64 code=%d raw=%s", code, raw)
	}
	files, _ = ans.Data["files"].([]interface{})
	if got := files[0].(map[string]interface{})["base64"].(string); got != base64.StdEncoding.EncodeToString(rawBin) {
		t.Fatalf("--base64 got=%q", got)
	}

	// extract --entry --out, --replace, --no-undo/--permanent
	singleOut := filepath.Join(root, "single.txt")
	_, raw, code = runJSONDispatch(t, "archive", "extract", rarPath, "--entry", "docs/note.txt", "--out", singleOut, "--json")
	if code != 0 {
		t.Fatalf("single extract code=%d raw=%s", code, raw)
	}
	got, err := os.ReadFile(singleOut)
	if err != nil || !bytes.Equal(got, note) {
		t.Fatalf("single extract content err=%v got=%q", err, got)
	}
	_, raw, code = runJSONDispatch(t, "archive", "extract", rarPath, "--entry", "docs/note.txt", "--out", singleOut, "--replace", "--permanent", "--json")
	if code != 0 {
		t.Fatalf("replace permanent code=%d raw=%s", code, raw)
	}

	// extract to <dir> with --dry-run writes nothing
	dryDir := filepath.Join(root, "dry")
	_, raw, code = runJSONDispatch(t, "archive", "extract", rarPath, "to", dryDir, "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("dry-run code=%d raw=%s", code, raw)
	}
	if _, err := os.Lstat(dryDir); !os.IsNotExist(err) {
		t.Fatalf("dry-run created %s", dryDir)
	}

	// extract to <dir> with --entries-from and undo journal
	listFile := filepath.Join(root, "pick.txt")
	if err := os.WriteFile(listFile, []byte("docs/note.txt\ndata/café file.bin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "out")
	ans, raw, code = runJSONDispatch(t, "archive", "extract", rarPath, "to", dest, "--entries-from", listFile, "--json")
	if code != 0 {
		t.Fatalf("extract to dir code=%d raw=%s", code, raw)
	}
	if ans.Numbers["writtenFiles"] != float64(2) {
		t.Fatalf("writtenFiles=%v want 2", ans.Numbers["writtenFiles"])
	}
	if got, err := os.ReadFile(filepath.Join(dest, "data", "café file.bin")); err != nil || !bytes.Equal(got, rawBin) {
		t.Fatalf("unicode entry mismatch err=%v got=%x", err, got)
	}
	if _, hasRunID := ans.Numbers["runId"]; !hasRunID {
		t.Fatalf("expected undo runId in numbers=%v", ans.Numbers)
	}

	// archive test
	ans, raw, code = runJSONDispatch(t, "archive", "test", rarPath, "--json")
	if code != 0 || ans.Numbers["testedEntries"] != float64(3) {
		t.Fatalf("test code=%d numbers=%v raw=%s", code, ans.Numbers, raw)
	}

	// archive_session.go stays zip-only.
	if _, answered, _ := sessionArchiveRead([]string{"extract", rarPath, "--entry", "docs/note.txt", "--text"}, root, func() bool { return false }); answered {
		t.Fatalf("sessionArchiveRead unexpectedly answered RAR archive")
	}
}

func TestArchiveRarSafetySolidEncryptedAndBombs(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()

	// Hostile RAR5: plain, redirect symlink, unix symlink, win reparse point, encrypted entry, forged ratio bomb.
	hostile := []testRar5Entry{
		{name: "plain.txt", data: []byte("safe"), hostOS: 0, attrs: 0x20},
		{name: "redir", hostOS: 1, attrs: 0xA1FF, linkType: 1, linkTarget: "plain.txt"},
		{name: "unixlink", hostOS: 1, attrs: 0xA1FF},
		{name: "reparse", hostOS: 0, attrs: 0x400},
		{name: "locked.bin", data: make([]byte, 16), encrypted: true, hostOS: 0, attrs: 0x20},
		{name: "forged_bomb.txt", data: []byte("1234567890"), unpacked: 100000, noCRC: true, hostOS: 0, attrs: 0x20},
	}
	hp := filepath.Join(root, "hostile.rar")
	if err := os.WriteFile(hp, buildRar5Archive(t, false, false, -1, false, false, hostile), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "archive", "list", hp, "--json")
	if code != 0 {
		t.Fatalf("hostile list code=%d raw=%s", code, raw)
	}
	rows := ans.Data["entries"].([]interface{})
	wantMeta := []struct{ link, enc bool }{
		{}, {link: true}, {link: true}, {link: true}, {enc: true}, {},
	}
	for i, w := range wantMeta {
		r := rows[i].(map[string]interface{})
		if r["isLink"] != w.link || r["encrypted"] != w.enc {
			t.Errorf("row[%d] got link=%v enc=%v want %+v", i, r["isLink"], r["encrypted"], w)
		}
	}

	dest := filepath.Join(root, "h_out")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"to", dest, "--entry", "redir", "--reject-links"}, reasonLinkEntry},
		{[]string{"to", dest, "--entry", "unixlink", "--reject-links"}, reasonLinkEntry},
		{[]string{"to", dest, "--entry", "reparse", "--reject-links"}, reasonLinkEntry},
		{[]string{"to", dest, "--entry", "forged_bomb.txt", "--max-ratio", "10"}, reasonRatioExceeded},
	} {
		args := append(append([]string{"archive", "extract", hp}, c.args...), "--json")
		_, raw, code = runJSONDispatch(t, args...)
		if code != 12 || !strings.Contains(raw, `"reasonCode":"`+c.want+`"`) {
			t.Errorf("%v: code=%d raw=%s", c.args, code, raw)
		}
		if _, err := os.Lstat(dest); !os.IsNotExist(err) {
			t.Fatalf("%v wrote %s", c.args, dest)
		}
	}

	// Encrypted entry refuses extract (leaving no empty folder), hash, read-entry, and test as exit 2 unsupported.
	encDir := filepath.Join(root, "enc_out")
	encEntries := []testRar5Entry{{name: "sub/locked.bin", data: make([]byte, 16), encrypted: true, hostOS: 0, attrs: 0x20}}
	ep := filepath.Join(root, "enc_entry.rar")
	if err := os.WriteFile(ep, buildRar5Archive(t, false, false, -1, false, false, encEntries), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"archive", "extract", ep, "to", encDir, "--json"},
		{"archive", "extract", ep, "--entry", "sub/locked.bin", "--base64", "--json"},
		{"archive", "list", ep, "--hash", "--json"},
		{"archive", "test", ep, "--json"},
	} {
		_, raw, code = runJSONDispatch(t, args...)
		if code != 2 || !strings.Contains(raw, `"reason":"unsupported"`) {
			t.Errorf("%v: code=%d want 2/unsupported raw=%s", args, code, raw)
		}
	}
	if _, err := os.Lstat(encDir); !os.IsNotExist(err) {
		t.Fatalf("encrypted extract left folder %s", encDir)
	}

	// Encrypted header RAR5 fails cleanly on open with exit 2 unsupported.
	ehp := filepath.Join(root, "enchdr.rar")
	if err := os.WriteFile(ehp, buildRar5Archive(t, false, false, -1, false, true, nil), 0o644); err != nil {
		t.Fatal(err)
	}
	_, raw, code = runJSONDispatch(t, "archive", "list", ehp, "--json")
	if code != 2 || !strings.Contains(raw, `"reason":"unsupported"`) {
		t.Fatalf("enchdr code=%d raw=%s", code, raw)
	}

	// Real compressed RAR5 solid archive (file 0 defines Huffman table; file 1 reuses table & sliding window).
	c0, d0 := encodeRar5RepeatA(4, true)
	c1, d1 := encodeRar5RepeatA(4, false)
	solidPath := filepath.Join(root, "solid.rar")
	solidBytes := buildRar5CompressedSolid(t, []rar5CompItem{
		{name: "part0.txt", packed: c0, decoded: d0, solid: false},
		{name: "part1.txt", packed: c1, decoded: d1, solid: true},
	})
	if err := os.WriteFile(solidPath, solidBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "archive", "test", solidPath, "--json")
	if code != 0 || ans.Numbers["testedEntries"] != float64(2) {
		t.Fatalf("solid test code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "archive", "list", solidPath, "--hash", "--json")
	if code != 0 {
		t.Fatalf("solid list --hash code=%d raw=%s", code, raw)
	}
	sRows := ans.Data["entries"].([]interface{})
	if sRows[1].(map[string]interface{})["hash"] != rarTestSHA256(d1) {
		t.Fatalf("solid hash mismatch row[1]=%v", sRows[1])
	}
	// Selective extract of solid part1 only (drains unpicked part0).
	sOut := filepath.Join(root, "solid_out")
	_, raw, code = runJSONDispatch(t, "archive", "extract", solidPath, "to", sOut, "--entry", "part1.txt", "--json")
	if code != 0 {
		t.Fatalf("solid selective extract code=%d raw=%s", code, raw)
	}
	if got, err := os.ReadFile(filepath.Join(sOut, "part1.txt")); err != nil || !bytes.Equal(got, d1) {
		t.Fatalf("solid part1 mismatch err=%v len=%d want=%d", err, len(got), len(d1))
	}
	// Single-entry extract of solid part1 via Open() fallback.
	sSingle := filepath.Join(root, "part1_single.txt")
	_, raw, code = runJSONDispatch(t, "archive", "extract", solidPath, "--entry", "part1.txt", "--out", sSingle, "--json")
	if code != 0 {
		t.Fatalf("solid single extract code=%d raw=%s", code, raw)
	}
	if got, err := os.ReadFile(sSingle); err != nil || !bytes.Equal(got, d1) {
		t.Fatalf("solid single mismatch err=%v len=%d want=%d", err, len(got), len(d1))
	}
	// --text on solid part1.
	ans, raw, code = runJSONDispatch(t, "archive", "extract", solidPath, "--entry", "part1.txt", "--text", "--max-bytes", "32768", "--json")
	if code != 0 || len(ans.Data["files"].([]interface{})[0].(map[string]interface{})["text"].(string)) != len(d1) {
		t.Fatalf("solid --text code=%d raw=%s", code, raw)
	}

	// Real compressed UnKnownSize RAR5 ratio bomb: passes header preflight, stopped mid-stream by archiveRatioBudget.
	cb, db := encodeRar5RepeatA(10, true)
	bombPath := filepath.Join(root, "unknown_bomb.rar")
	bombBytes := buildRar5CompressedSolid(t, []rar5CompItem{
		{name: "bomb.txt", packed: cb, decoded: db, unknownSize: true},
	})
	if err := os.WriteFile(bombPath, bombBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	bombOut := filepath.Join(root, "bomb_out")
	_, raw, code = runJSONDispatch(t, "archive", "extract", bombPath, "to", bombOut, "--max-ratio", "10", "--json")
	if code != 12 || !strings.Contains(raw, `"reasonCode":"`+reasonRatioExceeded+`"`) {
		t.Fatalf("unknownSize bomb code=%d want 12/ratio-exceeded raw=%s", code, raw)
	}

	// Path traversal refused before writing.
	travPath := filepath.Join(root, "trav.rar")
	if err := os.WriteFile(travPath, buildRar5Archive(t, false, false, -1, false, false, []testRar5Entry{
		{name: "../escape.txt", data: []byte("bad"), hostOS: 0, attrs: 0x20},
	}), 0o644); err != nil {
		t.Fatal(err)
	}
	travOut := filepath.Join(root, "trav_out")
	_, raw, code = runJSONDispatch(t, "archive", "extract", travPath, "to", travOut, "--json")
	if code != 12 {
		t.Fatalf("traversal code=%d want 12 raw=%s", code, raw)
	}
	if _, err := os.Lstat(filepath.Join(root, "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal wrote outside destination")
	}

	// Corrupt entry checksum defect (exit 1) and garbage .rar defect (exit 1).
	badPath := filepath.Join(root, "bad.rar")
	if err := os.WriteFile(badPath, buildRar5Archive(t, false, false, -1, false, false, []testRar5Entry{
		{name: "corrupt.txt", data: []byte("broken"), corruptCRC: true, hostOS: 0, attrs: 0x20},
	}), 0o644); err != nil {
		t.Fatal(err)
	}
	_, raw, code = runJSONDispatch(t, "archive", "test", badPath, "--json")
	if code != 1 || !strings.Contains(raw, "corrupt-entry") {
		t.Fatalf("corrupt test code=%d raw=%s", code, raw)
	}
	garbagePath := filepath.Join(root, "garbage.rar")
	if err := os.WriteFile(garbagePath, []byte("not a rar archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, raw, code = runJSONDispatch(t, "archive", "test", garbagePath, "--json")
	if code != 1 {
		t.Fatalf("garbage test code=%d raw=%s", code, raw)
	}
}

type rar5CompItem struct {
	name        string
	packed      []byte
	decoded     []byte
	solid       bool
	unknownSize bool
}

func buildRar5CompressedSolid(t *testing.T, items []rar5CompItem) []byte {
	t.Helper()
	var out bytes.Buffer
	out.Write(rar5Magic[:])
	var arcData bytes.Buffer
	appendUvarint(&arcData, 0x0004) // arc5Solid
	appendRar5Block(&out, 1, 0, arcData.Bytes(), nil, nil)
	for _, it := range items {
		var fflags uint64 = 0x0004 // has CRC32
		if it.unknownSize {
			fflags |= 0x0008
		}
		var data bytes.Buffer
		appendUvarint(&data, fflags)
		if it.unknownSize {
			appendUvarint(&data, 0)
		} else {
			appendUvarint(&data, uint64(len(it.decoded)))
		}
		appendUvarint(&data, 0x20) // FILE_ATTRIBUTE_ARCHIVE
		var cb [4]byte
		binary.LittleEndian.PutUint32(cb[:], crc32.ChecksumIEEE(it.decoded))
		data.Write(cb[:])
		var compFlags uint64 = 1 << 7 // method=1, algo=0
		if it.solid {
			compFlags |= 0x0040
		}
		appendUvarint(&data, compFlags)
		appendUvarint(&data, 0) // Windows
		appendUvarint(&data, uint64(len(it.name)))
		data.WriteString(it.name)
		appendRar5Block(&out, 2, 0x0002, data.Bytes(), nil, it.packed)
	}
	var endData bytes.Buffer
	appendUvarint(&endData, 0)
	appendRar5Block(&out, 5, 0, endData.Bytes(), nil, nil)
	return out.Bytes()
}

func TestArchiveRar4SplitCbrSfxAndRouting(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()

	// RAR4 with Unicode name, dir, DOS reparse point, high-word Unix symlink, encrypted entry.
	r4p := filepath.Join(root, "legacy.cbr")
	r4Bytes := buildRar4Archive(false, false, false, false, []testRar4Entry{
		{name: "dir", isDir: true, hostOS: 2, attrs: 0x10},
		{name: "page-é.txt", data: []byte("rar4 comic"), unicode: true, hostOS: 2, attrs: 0x20},
		{name: "reparse", hostOS: 2, attrs: 0x400},
		{name: "xlink", hostOS: 3, attrs: 0xA1FF0000},
		{name: "secret.txt", data: []byte("0123456789abcdef"), encrypted: true, hostOS: 2, attrs: 0x20},
	})
	if err := os.WriteFile(r4p, r4Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "archive", "list", r4p, "--json")
	if code != 0 {
		t.Fatalf("rar4 cbr list code=%d raw=%s", code, raw)
	}
	rows := ans.Data["entries"].([]interface{})
	if len(rows) != 5 {
		t.Fatalf("rar4 len=%d want 5", len(rows))
	}
	if rows[1].(map[string]interface{})["path"] != "page-é.txt" {
		t.Fatalf("rar4 unicode path=%v", rows[1])
	}
	if rows[2].(map[string]interface{})["isLink"] != true || rows[3].(map[string]interface{})["isLink"] != true {
		t.Fatalf("rar4 link detection failed: %v %v", rows[2], rows[3])
	}
	if rows[4].(map[string]interface{})["encrypted"] != true {
		t.Fatalf("rar4 encrypted flag missing: %v", rows[4])
	}
	out4 := filepath.Join(root, "out4")
	_, raw, code = runJSONDispatch(t, "archive", "extract", r4p, "to", out4, "--entry", "reparse", "--reject-links", "--json")
	if code != 12 || !strings.Contains(raw, `"reasonCode":"`+reasonLinkEntry+`"`) {
		t.Fatalf("rar4 --reject-links code=%d raw=%s", code, raw)
	}
	_, raw, code = runJSONDispatch(t, "archive", "extract", r4p, "--entry", "page-é.txt", "--text", "--json")
	if code != 0 || !strings.Contains(raw, "rar4 comic") {
		t.Fatalf("rar4 --text code=%d raw=%s", code, raw)
	}

	// RAR4 encrypted header.
	r4eh := filepath.Join(root, "r4_enc.rar")
	if err := os.WriteFile(r4eh, buildRar4Archive(false, false, false, true, nil), 0o644); err != nil {
		t.Fatal(err)
	}
	_, raw, code = runJSONDispatch(t, "archive", "list", r4eh, "--json")
	if code != 2 || !strings.Contains(raw, `"reason":"unsupported"`) {
		t.Fatalf("rar4 enchdr code=%d raw=%s", code, raw)
	}

	// RAR4 multi-volume (.rar + .r00).
	oldV1 := filepath.Join(root, "oldset.rar")
	oldV2 := filepath.Join(root, "oldset.r00")
	if err := os.WriteFile(oldV1, buildRar4Archive(true, true, true, false, []testRar4Entry{{name: "v1.txt", data: []byte("one"), hostOS: 2, attrs: 0x20}}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldV2, buildRar4Archive(true, true, false, false, []testRar4Entry{{name: "v2.txt", data: []byte("two"), hostOS: 2, attrs: 0x20}}), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "archive", "list", oldV1, "--json")
	if code != 0 {
		t.Fatalf("rar4 multi list code=%d raw=%s", code, raw)
	}
	oRows := ans.Data["entries"].([]interface{})
	if len(oRows) != 2 || oRows[0].(map[string]interface{})["split"] != true || oRows[1].(map[string]interface{})["split"] != true {
		t.Fatalf("rar4 multi rows=%v", oRows)
	}

	// RAR5 multi-volume (.part1.rar + .part2.rar) and missing continuation volume.
	p1 := filepath.Join(root, "newset.part1.rar")
	p2 := filepath.Join(root, "newset.part2.rar")
	b1 := buildRar5Archive(t, false, true, 0, true, false, []testRar5Entry{{name: "a.txt", data: []byte("alpha"), hostOS: 0, attrs: 0x20}})
	b2 := buildRar5Archive(t, false, true, 1, false, false, []testRar5Entry{{name: "b.txt", data: []byte("beta"), hostOS: 0, attrs: 0x20}})
	if err := os.WriteFile(p1, b1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, b2, 0o644); err != nil {
		t.Fatal(err)
	}
	ar, err := openArchiveRead(p1)
	if err != nil {
		t.Fatalf("open split rar5: %v", err)
	}
	totalVolBytes, err := ar.TotalArchiveBytes()
	ar.Close()
	if err != nil || totalVolBytes != int64(len(b1)+len(b2)) || !ar.IsSplit() {
		t.Fatalf("split total=%d want=%d split=%v err=%v", totalVolBytes, len(b1)+len(b2), ar.IsSplit(), err)
	}
	if err := os.Remove(p2); err != nil {
		t.Fatal(err)
	}
	_, raw, code = runJSONDispatch(t, "archive", "list", p1, "--json")
	if code != 1 || strings.Contains(raw, reasonArchiveMissing) {
		t.Fatalf("missing continuation vol code=%d raw=%s", code, raw)
	}

	// SFX .rar, misnamed .bin with RAR5 magic, RAR5 .cbr, and zip-backed .cbr fallthrough.
	sfxPayload := append(append([]byte("MZ"), make([]byte, 128)...), buildRar5Archive(t, false, false, -1, false, false, []testRar5Entry{
		{name: "sfx.txt", data: []byte("self"), hostOS: 0, attrs: 0x20},
	})...)
	sfxPath := filepath.Join(root, "stub.rar")
	if err := os.WriteFile(sfxPath, sfxPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code = runJSONDispatch(t, "archive", "test", sfxPath, "--json"); code != 0 {
		t.Fatalf("sfx .rar code=%d raw=%s", code, raw)
	}
	binPath := filepath.Join(root, "mystery.bin")
	if err := os.WriteFile(binPath, buildRar5Archive(t, false, false, -1, false, false, []testRar5Entry{
		{name: "m.txt", data: []byte("magic"), hostOS: 0, attrs: 0x20},
	}), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code = runJSONDispatch(t, "archive", "test", binPath, "--json"); code != 0 {
		t.Fatalf("magic .bin code=%d raw=%s", code, raw)
	}
	// Zip-backed .cbr must fall through cleanly to zip reader.
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	wf, _ := zw.Create("01.txt")
	_, _ = wf.Write([]byte("zip comic"))
	_ = zw.Close()
	zCbr := filepath.Join(root, "comic.cbr")
	if err := os.WriteFile(zCbr, zb.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "archive", "list", zCbr, "--json")
	if code != 0 {
		t.Fatalf("zip-backed .cbr code=%d raw=%s", code, raw)
	}
	zRow := ans.Data["entries"].([]interface{})[0].(map[string]interface{})
	if zRow["path"] != "01.txt" || zRow["crc32"] == "" {
		t.Fatalf("zip-backed .cbr did not route to zip: %v", zRow)
	}

	// Ensure unused json import isn't needed (sanity check JSON decoding helper).
	var check map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &check); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
}
