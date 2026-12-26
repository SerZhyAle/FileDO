//go:build windows

package fileident

import (
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Kinds of a Binary.
const (
	KindProgram   = "program"
	KindLibrary   = "library"
	KindInstaller = "installer"
)

// Binary is the build of a program, a library or an installer.
type Binary struct {
	Kind           string `json:"kind"`
	Architecture   string `json:"architecture,omitempty"`
	FileVersion    string `json:"fileVersion,omitempty"`
	ProductVersion string `json:"productVersion,omitempty"`
	// The versions as the maker wrote them, "7.6.11 SHA: 92361602" beside
	// "7.6.11.0": what Explorer and .NET show (FILEDO-1181).
	FileVersionText    string `json:"fileVersionText,omitempty"`
	ProductVersionText string `json:"productVersionText,omitempty"`
	// Unverified names each fact that could not be read, with the reason.
	Unverified map[string]string `json:"couldNotVerify,omitempty"`
}

func (b *Binary) fail(fact, why string) {
	if b.Unverified == nil {
		b.Unverified = map[string]string{}
	}
	b.Unverified[fact] = why
}

// String is the card line, without its label.
func (b *Binary) String() string {
	parts := []string{b.Kind}
	if b.Architecture != "" {
		parts = append(parts, b.Architecture)
	}
	if b.FileVersion != "" {
		parts = append(parts, "file version "+b.FileVersion)
	}
	if b.ProductVersion != "" {
		parts = append(parts, "product version "+b.ProductVersion)
	}
	for _, fact := range []string{"contents", "architecture", "version"} {
		if why, ok := b.Unverified[fact]; ok {
			parts = append(parts, fmt.Sprintf("%s %s (%s)", fact, CouldNotVerify, why))
		}
	}
	return strings.Join(parts, ", ")
}

func readPE(file io.ReaderAt, apiPath string) *Binary {
	b := &Binary{Kind: KindProgram}
	f, err := pe.NewFile(file)
	if err != nil {
		b.fail("architecture", "the program header is damaged or cut short: "+reason(err))
		return b
	}
	if f.Characteristics&pe.IMAGE_FILE_DLL != 0 {
		b.Kind = KindLibrary
	}
	b.Architecture = architecture(f)
	readVersion(b, apiPath)
	return b
}

func architecture(f *pe.File) string {
	switch f.Machine {
	case pe.IMAGE_FILE_MACHINE_AMD64:
		return "x64"
	case pe.IMAGE_FILE_MACHINE_ARM64:
		return "ARM64"
	case pe.IMAGE_FILE_MACHINE_ARMNT:
		return "ARM"
	case pe.IMAGE_FILE_MACHINE_I386:
		return clrArchitecture(f)
	}
	return fmt.Sprintf("machine 0x%04X", f.Machine)
}

// clrArchitecture tells a .NET "any processor" image, which carries the x86
// machine value, from a real x86 one by the flags of its CLR header.
func clrArchitecture(f *pe.File) string {
	const comDescriptor = 14
	var dir pe.DataDirectory
	if h, ok := f.OptionalHeader.(*pe.OptionalHeader32); ok && h.NumberOfRvaAndSizes > comDescriptor {
		dir = h.DataDirectory[comDescriptor]
	}
	if dir.VirtualAddress == 0 {
		return "x86"
	}
	for _, s := range f.Sections {
		if dir.VirtualAddress < s.VirtualAddress || dir.VirtualAddress-s.VirtualAddress >= s.Size {
			continue
		}
		head := make([]byte, 20)
		if _, err := s.ReadAt(head, int64(dir.VirtualAddress-s.VirtualAddress)); err != nil {
			break
		}
		const ilOnly, required32, preferred32 = 0x1, 0x2, 0x20000
		flags := binary.LittleEndian.Uint32(head[16:])
		switch {
		case flags&ilOnly == 0:
			return "x86"
		case flags&preferred32 != 0:
			return ".NET any processor (prefers 32-bit)"
		case flags&required32 != 0:
			return "x86"
		}
		return ".NET any processor"
	}
	return "x86"
}

// Version reads only the version resource of the program or library at apiPath,
// for a caller that needs no other fact of the file.
func Version(apiPath string) Binary {
	var b Binary
	readVersion(&b, apiPath)
	return b
}

// readVersion reads the version resource; a program without one simply has no
// version to show.
func readVersion(b *Binary, apiPath string) {
	var zero windows.Handle
	size, err := windows.GetFileVersionInfoSize(apiPath, &zero)
	if err != nil {
		if errors.Is(err, windows.ERROR_RESOURCE_DATA_NOT_FOUND) || errors.Is(err, windows.ERROR_RESOURCE_TYPE_NOT_FOUND) {
			return
		}
		b.fail("version", reason(err))
		return
	}
	if size == 0 {
		return
	}
	block := make([]byte, size)
	if err := windows.GetFileVersionInfo(apiPath, 0, size, unsafe.Pointer(&block[0])); err != nil {
		b.fail("version", reason(err))
		return
	}
	b.FileVersionText, b.ProductVersionText = versionTexts(block)
	var fixed *windows.VS_FIXEDFILEINFO
	var length uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&block[0]), `\`, unsafe.Pointer(&fixed), &length); err != nil {
		b.fail("version", reason(err))
		return
	}
	if fixed == nil || length < uint32(unsafe.Sizeof(*fixed)) {
		return
	}
	b.FileVersion = dotted(fixed.FileVersionMS, fixed.FileVersionLS)
	b.ProductVersion = dotted(fixed.ProductVersionMS, fixed.ProductVersionLS)
}

// versionTexts reads the two text values in the first language of the resource,
// then in the ones .NET falls back to when that language has no such text.
func versionTexts(block []byte) (file, product string) {
	tables := []string{}
	var pair *[2]uint16
	var length uint32
	if windows.VerQueryValue(unsafe.Pointer(&block[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&pair), &length) == nil && pair != nil && length >= 4 {
		tables = append(tables, fmt.Sprintf("%04X%04X", pair[0], pair[1]))
	}
	for _, table := range append(tables, "040904B0", "040904E4", "04090000") {
		file = versionText(block, table, "FileVersion")
		product = versionText(block, table, "ProductVersion")
		if file != "" || product != "" {
			break
		}
	}
	return file, product
}

func versionText(block []byte, table, name string) string {
	var text *uint16
	var length uint32 // in characters, with the closing zero
	if windows.VerQueryValue(unsafe.Pointer(&block[0]), `\StringFileInfo\`+table+`\`+name, unsafe.Pointer(&text), &length) != nil || text == nil || length == 0 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(unsafe.Slice(text, length)))
}

func dotted(ms, ls uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", ms>>16, ms&0xFFFF, ls>>16, ls&0xFFFF)
}
