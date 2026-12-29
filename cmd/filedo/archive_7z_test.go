//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ulikunitz/xz/lzma"

	"filedo/statedir"
)

type szTestEntry struct {
	name        string
	data        []byte
	isDir       bool
	attrs       uint32
	mod         time.Time
	noCRC       bool
	corruptCRC  bool
	corruptByte bool
	deflate     bool
	encrypted   bool
}

type szTestOpts struct {
	solid              bool
	compressHeaderLZMA bool
	encryptHeader      bool
	sfxPrefix          []byte
}

func szPutUint64(b *bytes.Buffer, v uint64) {
	if v < 0x80 {
		b.WriteByte(byte(v))
		return
	}
	var raw [9]byte
	raw[0] = 0xFF
	binary.LittleEndian.PutUint64(raw[1:], v)
	b.Write(raw[:])
}

func szPutBool(b *bytes.Buffer, bits []bool) {
	var cur byte
	mask := byte(0x80)
	for _, v := range bits {
		if v {
			cur |= mask
		}
		mask >>= 1
		if mask == 0 {
			b.WriteByte(cur)
			cur = 0
			mask = 0x80
		}
	}
	if mask != 0x80 {
		b.WriteByte(cur)
	}
}

func szPutOptionalCRC(b *bytes.Buffer, defined []bool, crcs []uint32) {
	all := true
	for _, d := range defined {
		if !d {
			all = false
			break
		}
	}
	if all {
		b.WriteByte(1)
	} else {
		b.WriteByte(0)
		szPutBool(b, defined)
	}
	for i, d := range defined {
		if d {
			_ = binary.Write(b, binary.LittleEndian, crcs[i])
		}
	}
}

func szFiletime(t time.Time) uint64 {
	const epochDiff = 116444736000000000 // 100ns ticks between 1601 and 1970
	return uint64(t.UTC().UnixNano()/100) + epochDiff
}

func szEncodeUTF16LE(s string) []byte {
	var b bytes.Buffer
	for _, r := range s {
		if r <= 0xFFFF {
			_ = binary.Write(&b, binary.LittleEndian, uint16(r))
		} else {
			r -= 0x10000
			_ = binary.Write(&b, binary.LittleEndian, uint16(0xD800+(r>>10)))
			_ = binary.Write(&b, binary.LittleEndian, uint16(0xDC00+(r&0x3FF)))
		}
	}
	_ = binary.Write(&b, binary.LittleEndian, uint16(0))
	return b.Bytes()
}

func szFlateCompress(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func szLZMACompress(t *testing.T, data []byte) (props []byte, packed []byte) {
	t.Helper()
	var buf bytes.Buffer
	w, err := lzma.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	if len(raw) < 13 {
		t.Fatalf("short lzma output: %d", len(raw))
	}
	return append([]byte(nil), raw[:5]...), append([]byte(nil), raw[13:]...)
}

func buildSynthetic7z(t *testing.T, entries []szTestEntry, opts szTestOpts) []byte {
	t.Helper()

	type folderSpec struct {
		coderID      []byte
		props        []byte
		packed       []byte
		unpackSize   uint64
		fileIndices  []int // indices into nonEmpty list
		hasFolderCRC bool
		folderCRC    uint32
	}

	var nonEmpty []szTestEntry
	for _, e := range entries {
		if !e.isDir && len(e.data) > 0 {
			nonEmpty = append(nonEmpty, e)
		}
	}

	var folders []folderSpec
	if opts.solid && len(nonEmpty) > 0 {
		var joined bytes.Buffer
		var idxs []int
		useDeflate := false
		useEnc := false
		for i, e := range nonEmpty {
			joined.Write(e.data)
			idxs = append(idxs, i)
			if e.deflate {
				useDeflate = true
			}
			if e.encrypted {
				useEnc = true
			}
		}
		raw := joined.Bytes()
		fs := folderSpec{
			coderID:     sevenZipCopyCoderID,
			packed:      append([]byte(nil), raw...),
			unpackSize:  uint64(len(raw)),
			fileIndices: idxs,
		}
		if useEnc {
			fs.coderID = sevenZipAESCoderID
			fs.props = []byte{0xC0, 0x00, 0x01, 0x02}
			pad := make([]byte, ((len(raw)+15)/16)*16)
			copy(pad, raw)
			fs.packed = pad
		} else if useDeflate {
			fs.coderID = []byte{0x04, 0x01, 0x08}
			fs.packed = szFlateCompress(t, raw)
		}
		folders = append(folders, fs)
	} else {
		for i, e := range nonEmpty {
			payload := append([]byte(nil), e.data...)
			if e.corruptByte && len(payload) > 0 {
				payload[0] ^= 0xFF
			}
			fs := folderSpec{
				coderID:     sevenZipCopyCoderID,
				packed:      payload,
				unpackSize:  uint64(len(e.data)),
				fileIndices: []int{i},
			}
			if e.encrypted {
				fs.coderID = sevenZipAESCoderID
				fs.props = []byte{0xC0, 0x00, 0x01, 0x02}
				pad := make([]byte, ((len(e.data)+15)/16)*16)
				copy(pad, e.data)
				fs.packed = pad
			} else if e.deflate {
				fs.coderID = []byte{0x04, 0x01, 0x08}
				fs.packed = szFlateCompress(t, payload)
			}
			if !e.noCRC {
				fs.hasFolderCRC = true
				fs.folderCRC = crc32.ChecksumIEEE(e.data)
				if e.corruptCRC {
					fs.folderCRC ^= 0xDEADBEEF
				}
			}
			folders = append(folders, fs)
		}
	}

	var streams bytes.Buffer
	var packSizes []uint64
	for _, f := range folders {
		streams.Write(f.packed)
		packSizes = append(packSizes, uint64(len(f.packed)))
	}

	var hdr bytes.Buffer
	hdr.WriteByte(szIDHeader)

	if len(folders) > 0 {
		hdr.WriteByte(szIDMainStreamsInfo)

		// PackInfo
		hdr.WriteByte(szIDPackInfo)
		szPutUint64(&hdr, 0)
		szPutUint64(&hdr, uint64(len(packSizes)))
		hdr.WriteByte(szIDSize)
		for _, ps := range packSizes {
			szPutUint64(&hdr, ps)
		}
		hdr.WriteByte(szIDEnd)

		// UnpackInfo
		hdr.WriteByte(szIDUnpackInfo)
		hdr.WriteByte(szIDFolder)
		szPutUint64(&hdr, uint64(len(folders)))
		hdr.WriteByte(0) // external = 0
		for _, f := range folders {
			szPutUint64(&hdr, 1) // 1 coder
			flags := byte(len(f.coderID))
			if len(f.props) > 0 {
				flags |= 0x20
			}
			hdr.WriteByte(flags)
			hdr.Write(f.coderID)
			if len(f.props) > 0 {
				szPutUint64(&hdr, uint64(len(f.props)))
				hdr.Write(f.props)
			}
		}
		hdr.WriteByte(szIDCodersUnpackSize)
		for _, f := range folders {
			szPutUint64(&hdr, f.unpackSize)
		}
		anyFolderCRC := false
		fDefined := make([]bool, len(folders))
		fCRCs := make([]uint32, len(folders))
		for i, f := range folders {
			if f.hasFolderCRC {
				anyFolderCRC = true
				fDefined[i] = true
				fCRCs[i] = f.folderCRC
			}
		}
		if anyFolderCRC {
			hdr.WriteByte(szIDCRC)
			szPutOptionalCRC(&hdr, fDefined, fCRCs)
		}
		hdr.WriteByte(szIDEnd)

		// SubStreamsInfo
		hdr.WriteByte(szIDSubStreamsInfo)
		if opts.solid {
			hdr.WriteByte(szIDNumUnpackStream)
			for _, f := range folders {
				szPutUint64(&hdr, uint64(len(f.fileIndices)))
			}
			hdr.WriteByte(szIDSize)
			for _, f := range folders {
				for k := 0; k < len(f.fileIndices)-1; k++ {
					szPutUint64(&hdr, uint64(len(nonEmpty[f.fileIndices[k]].data)))
				}
			}
			sDefined := make([]bool, len(nonEmpty))
			sCRCs := make([]uint32, len(nonEmpty))
			anySubCRC := false
			for i, e := range nonEmpty {
				if !e.noCRC {
					anySubCRC = true
					sDefined[i] = true
					sCRCs[i] = crc32.ChecksumIEEE(e.data)
					if e.corruptCRC {
						sCRCs[i] ^= 0xDEADBEEF
					}
				}
			}
			if anySubCRC {
				hdr.WriteByte(szIDCRC)
				szPutOptionalCRC(&hdr, sDefined, sCRCs)
			}
		}
		hdr.WriteByte(szIDEnd)

		hdr.WriteByte(szIDEnd) // end MainStreamsInfo
	}

	// FilesInfo
	hdr.WriteByte(szIDFilesInfo)
	szPutUint64(&hdr, uint64(len(entries)))

	var emptyStream []bool
	var emptyFile []bool
	hasEmpty := false
	hasEmptyFile := false
	for _, e := range entries {
		isEmpty := e.isDir || len(e.data) == 0
		emptyStream = append(emptyStream, isEmpty)
		if isEmpty {
			hasEmpty = true
			ef := !e.isDir && len(e.data) == 0
			emptyFile = append(emptyFile, ef)
			if ef {
				hasEmptyFile = true
			}
		}
	}
	if hasEmpty {
		var eb bytes.Buffer
		szPutBool(&eb, emptyStream)
		hdr.WriteByte(szIDEmptyStream)
		szPutUint64(&hdr, uint64(eb.Len()))
		hdr.Write(eb.Bytes())
	}
	if hasEmptyFile {
		var efb bytes.Buffer
		szPutBool(&efb, emptyFile)
		hdr.WriteByte(szIDEmptyFile)
		szPutUint64(&hdr, uint64(efb.Len()))
		hdr.Write(efb.Bytes())
	}

	var nb bytes.Buffer
	nb.WriteByte(0) // external = 0
	for _, e := range entries {
		nb.Write(szEncodeUTF16LE(e.name))
	}
	hdr.WriteByte(szIDName)
	szPutUint64(&hdr, uint64(nb.Len()))
	hdr.Write(nb.Bytes())

	var attrDef []bool
	anyAttr := false
	for _, e := range entries {
		def := e.attrs != 0
		attrDef = append(attrDef, def)
		if def {
			anyAttr = true
		}
	}
	if anyAttr {
		var ab bytes.Buffer
		ab.WriteByte(1) // all defined
		ab.WriteByte(0) // external = 0
		for _, e := range entries {
			_ = binary.Write(&ab, binary.LittleEndian, e.attrs)
		}
		hdr.WriteByte(szIDWinAttributes)
		szPutUint64(&hdr, uint64(ab.Len()))
		hdr.Write(ab.Bytes())
	}

	var modDef []bool
	anyMod := false
	for _, e := range entries {
		def := !e.mod.IsZero()
		modDef = append(modDef, def)
		if def {
			anyMod = true
		}
	}
	if anyMod {
		var mb bytes.Buffer
		allMod := true
		for _, d := range modDef {
			if !d {
				allMod = false
				break
			}
		}
		if allMod {
			mb.WriteByte(1)
		} else {
			mb.WriteByte(0)
			szPutBool(&mb, modDef)
		}
		mb.WriteByte(0) // external = 0
		for i, e := range entries {
			if modDef[i] {
				_ = binary.Write(&mb, binary.LittleEndian, szFiletime(e.mod))
			}
		}
		hdr.WriteByte(szIDMTime)
		szPutUint64(&hdr, uint64(mb.Len()))
		hdr.Write(mb.Bytes())
	}

	hdr.WriteByte(szIDEnd) // end FilesInfo
	hdr.WriteByte(szIDEnd) // end Header

	nextHdr := hdr.Bytes()
	if opts.encryptHeader || opts.compressHeaderLZMA {
		pos := uint64(streams.Len())
		var enc bytes.Buffer
		enc.WriteByte(szIDEncodedHeader)
		if opts.encryptHeader {
			// Single 7zAES coder wrapping dummy ciphertext bytes.
			cipherBytes := make([]byte, 16)
			streams.Write(cipherBytes)
			enc.WriteByte(szIDPackInfo)
			szPutUint64(&enc, pos)
			szPutUint64(&enc, 1)
			enc.WriteByte(szIDSize)
			szPutUint64(&enc, uint64(len(cipherBytes)))
			enc.WriteByte(szIDEnd)
			enc.WriteByte(szIDUnpackInfo)
			enc.WriteByte(szIDFolder)
			szPutUint64(&enc, 1)
			hdrByte := byte(len(sevenZipAESCoderID)) | 0x20
			enc.WriteByte(0) // external
			szPutUint64(&enc, 1)
			enc.WriteByte(hdrByte)
			enc.Write(sevenZipAESCoderID)
			props := []byte{0xC0, 0x00, 0x01, 0x02}
			szPutUint64(&enc, uint64(len(props)))
			enc.Write(props)
			enc.WriteByte(szIDCodersUnpackSize)
			szPutUint64(&enc, uint64(len(cipherBytes)))
			enc.WriteByte(szIDEnd)
			enc.WriteByte(szIDEnd)
		} else {
			props, packed := szLZMACompress(t, nextHdr)
			streams.Write(packed)
			enc.WriteByte(szIDPackInfo)
			szPutUint64(&enc, pos)
			szPutUint64(&enc, 1)
			enc.WriteByte(szIDSize)
			szPutUint64(&enc, uint64(len(packed)))
			enc.WriteByte(szIDEnd)
			enc.WriteByte(szIDUnpackInfo)
			enc.WriteByte(szIDFolder)
			szPutUint64(&enc, 1)
			enc.WriteByte(0) // external
			szPutUint64(&enc, 1)
			enc.WriteByte(byte(len(sevenZipLZMACoderID)) | 0x20)
			enc.Write(sevenZipLZMACoderID)
			szPutUint64(&enc, uint64(len(props)))
			enc.Write(props)
			enc.WriteByte(szIDCodersUnpackSize)
			szPutUint64(&enc, uint64(len(nextHdr)))
			enc.WriteByte(szIDCRC)
			szPutOptionalCRC(&enc, []bool{true}, []uint32{crc32.ChecksumIEEE(nextHdr)})
			enc.WriteByte(szIDEnd)
			enc.WriteByte(szIDEnd)
		}
		nextHdr = enc.Bytes()
	}

	var start [20]byte
	binary.LittleEndian.PutUint64(start[0:8], uint64(streams.Len()))
	binary.LittleEndian.PutUint64(start[8:16], uint64(len(nextHdr)))
	binary.LittleEndian.PutUint32(start[16:20], crc32.ChecksumIEEE(nextHdr))

	var out bytes.Buffer
	out.Write(opts.sfxPrefix)
	out.Write(sevenZipMagic[:])
	out.Write([]byte{0x00, 0x04})
	_ = binary.Write(&out, binary.LittleEndian, crc32.ChecksumIEEE(start[:]))
	out.Write(start[:])
	out.Write(streams.Bytes())
	out.Write(nextHdr)
	return out.Bytes()
}

func writeFileBytes(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestArchive7zListAndInspect(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	mod := time.Date(2026, 5, 10, 12, 30, 0, 0, time.UTC)
	plainText := "hello 7z world\nline two"
	unicodeText := "привіт світ"
	data := buildSynthetic7z(t, []szTestEntry{
		{name: "folder", isDir: true, attrs: 0x10, mod: mod},
		{name: "empty.txt", attrs: 0x20, mod: mod},
		{name: "plain.txt", data: []byte(plainText), attrs: 0x21, mod: mod},
		{name: "папка пробел/файл тест.txt", data: []byte(unicodeText), attrs: 0x20, mod: mod},
		{name: "nocrc.txt", data: []byte("no-crc"), attrs: 0x20, noCRC: true, mod: mod},
		{name: "unixlink", data: []byte("plain.txt"), attrs: 0xA1FF0000},
		{name: "winlink", data: []byte("target"), attrs: 0x0400},
		{name: "secret.bin", data: []byte("secret-bytes"), encrypted: true},
	}, szTestOpts{compressHeaderLZMA: true})
	p := filepath.Join(root, "sample.7z")
	writeFileBytes(t, p, data)

	// List with --hash and --read-entry (exact + glob + --ignore-case + --encoding).
	ans, raw, code := runJSONDispatch(t, "archive", "list", p, "--hash", "--read-entry", "PLAIN.TXT", "--read-entry", "*.txt", "--ignore-case", "--encoding", "utf-8", "--json")
	if code != 2 {
		t.Fatalf("expected exit 2 due to encrypted secret.bin during --hash, got %d raw=%s", code, raw)
	}
	rows, _ := ans.Data["entries"].([]interface{})
	if len(rows) != 8 {
		t.Fatalf("entries len=%d raw=%s", len(rows), raw)
	}
	rowBy := map[string]map[string]interface{}{}
	for _, item := range rows {
		m := item.(map[string]interface{})
		rowBy[m["path"].(string)] = m
	}
	if rowBy["folder/"]["dir"] != true && rowBy["folder"]["dir"] != true {
		t.Errorf("folder dir missing: %v", rows[0])
	}
	plainRow := rowBy["plain.txt"]
	wantSum := sha256.Sum256([]byte(plainText))
	if plainRow["hash"] != hex.EncodeToString(wantSum[:]) || plainRow["sha256"] != hex.EncodeToString(wantSum[:]) {
		t.Errorf("plain.txt hash mismatch: %v", plainRow)
	}
	if plainRow["compressedSize"].(float64) <= 0 || plainRow["isLink"] != false || plainRow["encrypted"] != false || plainRow["split"] != false {
		t.Errorf("plain.txt metadata unexpected: %v", plainRow)
	}
	if rowBy["nocrc.txt"]["crc32"] != "" {
		t.Errorf("nocrc.txt crc32 = %v, want empty", rowBy["nocrc.txt"]["crc32"])
	}
	if rowBy["unixlink"]["isLink"] != true || rowBy["unixlink"]["externalAttributes"] != float64(0xA1FF0000) {
		t.Errorf("unixlink = %v", rowBy["unixlink"])
	}
	if rowBy["winlink"]["isLink"] != true || rowBy["winlink"]["externalAttributes"] != float64(0x0400) {
		t.Errorf("winlink = %v", rowBy["winlink"])
	}
	if rowBy["secret.bin"]["encrypted"] != true || rowBy["secret.bin"]["reason"] != reasonUnsupported {
		t.Errorf("secret.bin = %v", rowBy["secret.bin"])
	}
	files, _ := ans.Data["files"].([]interface{})
	if len(files) < 3 {
		t.Fatalf("read-entry files len=%d raw=%s", len(files), raw)
	}
	foundUnicode := false
	for _, f := range files {
		fm := f.(map[string]interface{})
		if fm["entry"] == "папка пробел/файл тест.txt" && fm["text"] == unicodeText {
			foundUnicode = true
		}
	}
	if !foundUnicode {
		t.Errorf("unicode entry not read: %v", files)
	}

	// Plain list without --hash exits 0.
	_, raw, code = runJSONDispatch(t, "archive", "list", p, "--json")
	if code != 0 {
		t.Fatalf("plain list code=%d raw=%s", code, raw)
	}

	// --max-bytes refusal on --read-entry.
	ans, raw, code = runJSONDispatch(t, "archive", "list", p, "--read-entry", "plain.txt", "--max-bytes", "5", "--json")
	if code != 10 || !strings.Contains(raw, `"reason":"file-too-large"`) {
		t.Fatalf("--max-bytes: code=%d raw=%s ans=%+v", code, raw, ans)
	}
}

func TestArchive7zExtractAndSafety(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	bomb := bytes.Repeat([]byte("a"), 100000)
	mod := time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)

	hostile := buildSynthetic7z(t, []szTestEntry{
		{name: "plain.txt", data: []byte("safe-content"), attrs: 0x20, mod: mod},
		{name: "café notes.txt", data: []byte("espresso"), attrs: 0x20, mod: mod},
		{name: "unixlink", data: []byte("plain.txt"), attrs: 0xA1FF0000},
		{name: "winlink", data: []byte("plain.txt"), attrs: 0x0400},
		{name: "bomb.txt", data: bomb, deflate: true},
		{name: "secret.bin", data: []byte("hidden"), encrypted: true},
	}, szTestOpts{})
	hp := filepath.Join(root, "hostile.7z")
	writeFileBytes(t, hp, hostile)

	dest := filepath.Join(root, "out")
	one := filepath.Join(root, "one.bin")

	// --reject-links and --max-ratio refuse before writing anything.
	for _, c := range []struct {
		args []string
		code string
		want int
	}{
		{[]string{"to", dest, "--reject-links"}, reasonLinkEntry, 2},
		{[]string{"to", dest, "--entry", "winlink", "--reject-links"}, reasonLinkEntry, 1},
		{[]string{"to", dest, "--max-ratio", "10"}, reasonRatioExceeded, 1},
		{[]string{"to", dest, "--reject-links", "--dry-run"}, reasonLinkEntry, 2},
		{[]string{"--entry", "unixlink", "--out", one, "--reject-links"}, reasonLinkEntry, 1},
		{[]string{"--entry", "bomb.txt", "--out", one, "--max-ratio=10"}, reasonRatioExceeded, 1},
	} {
		args := append([]string{"archive", "extract", hp}, c.args...)
		ans, raw, code := runJSONDispatch(t, append(args, "--json")...)
		if code != 12 || !strings.Contains(raw, `"reasonCode":"`+c.code+`"`) || ans.Numbers["refusedEntries"] != float64(c.want) {
			t.Errorf("%v: code=%d raw=%s", c.args, code, raw)
		}
		for _, target := range []string{dest, one} {
			if _, err := os.Lstat(target); !os.IsNotExist(err) {
				t.Fatalf("%v wrote %s", c.args, target)
			}
		}
	}

	// Encrypted entry refuses on extract (--entry --out, to <dir>, --text, --base64) without writing target files or folders.
	for _, args := range [][]string{
		{"archive", "extract", hp, "--entry", "secret.bin", "--out", one, "--json"},
		{"archive", "extract", hp, "to", dest, "--entry", "secret.bin", "--json"},
		{"archive", "extract", hp, "--entry", "secret.bin", "--text", "--json"},
		{"archive", "extract", hp, "--entry", "secret.bin", "--base64", "--json"},
		{"archive", "test", hp, "--json"},
	} {
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 2 || !strings.Contains(raw, `"reason":"unsupported"`) {
			t.Errorf("%v: code=%d raw=%s ans=%+v", args, code, raw, ans)
		}
		for _, target := range []string{dest, one} {
			if _, err := os.Lstat(target); !os.IsNotExist(err) {
				t.Fatalf("encrypted %v wrote %s", args, target)
			}
		}
	}

	// Dry run writes nothing.
	_, raw, code := runJSONDispatch(t, "archive", "extract", hp, "to", dest, "--entry", "plain.txt", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("dry-run code=%d raw=%s", code, raw)
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("dry-run created %s", dest)
	}

	// Safe extract --entry --out, --replace, --no-undo, and to <dir>.
	ans, raw, code := runJSONDispatch(t, "archive", "extract", hp, "--entry", "plain.txt", "--out", one, "--json")
	if code != 0 || ans.Data["runId"] == nil {
		t.Fatalf("--entry --out code=%d raw=%s", code, raw)
	}
	if got, _ := os.ReadFile(one); string(got) != "safe-content" {
		t.Fatalf("one = %q", got)
	}
	_, raw, code = runJSONDispatch(t, "archive", "extract", hp, "--entry", "café notes.txt", "--out", one, "--replace", "--no-undo", "--json")
	if code != 0 {
		t.Fatalf("--replace --no-undo code=%d raw=%s", code, raw)
	}
	if got, _ := os.ReadFile(one); string(got) != "espresso" {
		t.Fatalf("replaced one = %q", got)
	}

	ans, raw, code = runJSONDispatch(t, "archive", "extract", hp, "to", dest, "--entry", "plain.txt", "--entry", "café notes.txt", "--reject-links", "--max-ratio", "10", "--json")
	if code != 0 || ans.Numbers["writtenFiles"] != float64(2) {
		t.Fatalf("to <dir> code=%d raw=%s", code, raw)
	}

	// --text and --base64.
	ans, raw, code = runJSONDispatch(t, "archive", "extract", hp, "--entry", "plain.txt", "--text", "--json")
	if code != 0 {
		t.Fatalf("--text code=%d raw=%s", code, raw)
	}
	if ans.Data["files"].([]interface{})[0].(map[string]interface{})["text"] != "safe-content" {
		t.Fatalf("--text data=%v", ans.Data["files"])
	}
	ans, raw, code = runJSONDispatch(t, "archive", "extract", hp, "--entry", "café notes.txt", "--base64", "--json")
	if code != 0 {
		t.Fatalf("--base64 code=%d raw=%s", code, raw)
	}
	wantB64 := base64.StdEncoding.EncodeToString([]byte("espresso"))
	if ans.Data["files"].([]interface{})[0].(map[string]interface{})["base64"] != wantB64 {
		t.Fatalf("--base64 data=%v", ans.Data["files"])
	}

	// Path traversal refusal.
	trav := buildSynthetic7z(t, []szTestEntry{
		{name: "../escape.txt", data: []byte("boom")},
		{name: "C:/drive.txt", data: []byte("boom")},
		{name: "ok.txt", data: []byte("ok")},
	}, szTestOpts{})
	tp := filepath.Join(root, "trav.7z")
	writeFileBytes(t, tp, trav)
	tdest := filepath.Join(root, "tdest")
	ans, raw, code = runJSONDispatch(t, "archive", "extract", tp, "to", tdest, "--json")
	if code != 12 || ans.Numbers["refusedEntries"] != float64(2) || ans.Numbers["writtenFiles"] != float64(1) {
		t.Fatalf("traversal code=%d raw=%s", code, raw)
	}
	if _, err := os.Lstat(filepath.Join(root, "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal escaped target dir")
	}

	// Target reparse-point refusal (junction inside dest).
	jRoot := filepath.Join(root, "jdest")
	jOutside := filepath.Join(root, "joutside")
	if err := os.MkdirAll(jRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(jOutside, 0o755); err != nil {
		t.Fatal(err)
	}
	jLink := filepath.Join(jRoot, "sub")
	if err := exec.Command("cmd", "/c", "mklink", "/J", jLink, jOutside).Run(); err != nil {
		t.Skipf("mklink /J unavailable: %v", err)
	}
	defer os.Remove(jLink)
	jArc := buildSynthetic7z(t, []szTestEntry{{name: "sub/pwn.txt", data: []byte("x")}}, szTestOpts{})
	jp := filepath.Join(root, "j.7z")
	writeFileBytes(t, jp, jArc)
	ans, raw, code = runJSONDispatch(t, "archive", "extract", jp, "to", jRoot, "--json")
	if code != 12 || ans.Numbers["refusedEntries"] != float64(1) {
		t.Fatalf("reparse target code=%d raw=%s", code, raw)
	}
	if _, err := os.Lstat(filepath.Join(jOutside, "pwn.txt")); !os.IsNotExist(err) {
		t.Fatalf("wrote through junction")
	}
}

func TestArchive7zSolidEncryptedHeaderCorruptSplitAndRouting(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()

	// Solid archive: per-entry compressedSize is 0, whole-archive --max-ratio refuses.
	solid := buildSynthetic7z(t, []szTestEntry{
		{name: "a.txt", data: bytes.Repeat([]byte("a"), 50000), deflate: true},
		{name: "b.txt", data: bytes.Repeat([]byte("b"), 50000), deflate: true},
	}, szTestOpts{solid: true})
	sp := filepath.Join(root, "solid.7z")
	writeFileBytes(t, sp, solid)
	ans, raw, code := runJSONDispatch(t, "archive", "list", sp, "--json")
	if code != 0 {
		t.Fatalf("solid list code=%d raw=%s", code, raw)
	}
	for _, item := range ans.Data["entries"].([]interface{}) {
		m := item.(map[string]interface{})
		if m["compressedSize"] != float64(0) {
			t.Errorf("solid compressedSize = %v, want 0", m["compressedSize"])
		}
	}
	sdest := filepath.Join(root, "sdest")
	_, raw, code = runJSONDispatch(t, "archive", "extract", sp, "to", sdest, "--max-ratio", "10", "--json")
	if code != 12 || !strings.Contains(raw, `"reasonCode":"ratio-exceeded"`) {
		t.Fatalf("solid --max-ratio code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "archive", "test", sp, "--json"); code != 0 {
		t.Fatalf("solid test code=%d raw=%s", code, raw)
	}

	// Encrypted header fails cleanly as unsupported (exit 2), not corrupt (exit 1).
	encHdr := buildSynthetic7z(t, []szTestEntry{{name: "a.txt", data: []byte("secret")}}, szTestOpts{encryptHeader: true})
	ep := filepath.Join(root, "enchdr.7z")
	writeFileBytes(t, ep, encHdr)
	for _, sub := range [][]string{
		{"archive", "list", ep, "--json"},
		{"archive", "test", ep, "--json"},
	} {
		_, raw, code := runJSONDispatch(t, sub...)
		if code != 2 || !strings.Contains(raw, `"reason":"unsupported"`) {
			t.Errorf("%v: code=%d raw=%s", sub, code, raw)
		}
	}

	// Corrupt entry fails archive test as defect (exit 1).
	bad := buildSynthetic7z(t, []szTestEntry{{name: "bad.txt", data: []byte("hello"), corruptCRC: true}}, szTestOpts{})
	bp := filepath.Join(root, "bad.7z")
	writeFileBytes(t, bp, bad)
	_, raw, code = runJSONDispatch(t, "archive", "test", bp, "--json")
	if code != 1 || !strings.Contains(raw, "corrupt-entry") {
		t.Fatalf("corrupt test code=%d raw=%s", code, raw)
	}

	// Truncated/garbage .7z fails as defect (exit 1).
	gp := filepath.Join(root, "garbage.7z")
	writeFileBytes(t, gp, []byte("not a 7z archive at all"))
	_, raw, code = runJSONDispatch(t, "archive", "list", gp, "--json")
	if code != 1 {
		t.Fatalf("garbage .7z code=%d raw=%s", code, raw)
	}

	// Multi-volume .7z.001 + .7z.002 sets split=true and sums volume sizes.
	cut := len(solid) / 2
	v1 := filepath.Join(root, "multi.7z.001")
	v2 := filepath.Join(root, "multi.7z.002")
	writeFileBytes(t, v1, solid[:cut])
	writeFileBytes(t, v2, solid[cut:])
	ans, raw, code = runJSONDispatch(t, "archive", "list", v1, "--json")
	if code != 0 {
		t.Fatalf("multi list code=%d raw=%s", code, raw)
	}
	for _, item := range ans.Data["entries"].([]interface{}) {
		if item.(map[string]interface{})["split"] != true {
			t.Errorf("multi entry split != true: %v", item)
		}
	}
	ar, err := openArchiveRead(v1)
	if err != nil {
		t.Fatal(err)
	}
	totalVol, err := ar.TotalArchiveBytes()
	ar.Close()
	if err != nil || totalVol != int64(len(solid)) {
		t.Fatalf("TotalArchiveBytes = %d err=%v, want %d", totalVol, err, len(solid))
	}

	// Misnamed 7z (magic routing) and SFX .7z.
	misnamed := filepath.Join(root, "renamed.bin")
	good := buildSynthetic7z(t, []szTestEntry{{name: "ok.txt", data: []byte("ok")}}, szTestOpts{})
	writeFileBytes(t, misnamed, good)
	if _, raw, code := runJSONDispatch(t, "archive", "test", misnamed, "--json"); code != 0 {
		t.Fatalf("misnamed 7z test code=%d raw=%s", code, raw)
	}
	sfx := buildSynthetic7z(t, []szTestEntry{{name: "ok.txt", data: []byte("sfx-ok")}}, szTestOpts{sfxPrefix: append([]byte("MZ"), make([]byte, 128)...)})
	sfxPath := filepath.Join(root, "stub.7z")
	writeFileBytes(t, sfxPath, sfx)
	if _, raw, code := runJSONDispatch(t, "archive", "test", sfxPath, "--json"); code != 0 {
		t.Fatalf("sfx .7z test code=%d raw=%s", code, raw)
	}

	// Zip file renamed to .7z stays routed to zip.
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	fw, _ := zw.Create("zip.txt")
	_, _ = fw.Write([]byte("zip-body"))
	_ = zw.Close()
	zAs7z := filepath.Join(root, "actually_zip.7z")
	writeFileBytes(t, zAs7z, zb.Bytes())
	ans, raw, code = runJSONDispatch(t, "archive", "list", zAs7z, "--json")
	if code != 0 || ans.Data["entries"].([]interface{})[0].(map[string]interface{})["path"] != "zip.txt" {
		t.Fatalf("zip-as-7z code=%d raw=%s", code, raw)
	}

	// Resident archive_session leaves 7z to child process.
	_, answered, _ := sessionArchiveRead([]string{"extract", sp, "--entry", "a.txt", "--text"}, root, func() bool { return false })
	if answered {
		t.Fatalf("sessionArchiveRead unexpectedly answered a 7z archive")
	}

	// Sanity: JSON output stays valid.
	if !json.Valid([]byte(strings.TrimSpace(raw))) {
		t.Fatalf("invalid json: %s", raw)
	}

	// Omitted CRC32 passes archive test without false defect.
	noCRC := buildSynthetic7z(t, []szTestEntry{{name: "nocrc.txt", data: []byte("abc"), noCRC: true}}, szTestOpts{})
	np := filepath.Join(root, "nocrc.7z")
	writeFileBytes(t, np, noCRC)
	if _, raw, code := runJSONDispatch(t, "archive", "test", np, "--json"); code != 0 {
		t.Fatalf("nocrc test code=%d raw=%s", code, raw)
	}
}
