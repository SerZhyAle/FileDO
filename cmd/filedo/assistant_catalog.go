//go:build windows
// +build windows

package main

// The installed CLI and desktop assistant catalog for FileDO folder handoff
// (FILEDO-0739, FILEDO-0753, SIBLING-INVOCATION 0.6 rule 8, section 7 items
// B-C, and section 8 items B-C).
// Strictly read-only discovery with carried-copy exclusion, passive version
// tie-breaking across all sources, passive cache identity without cliVersion,
// and per-host pinning with an authoritative stale pin. No launch execution,
// no CLI verbs, no Explorer surface, no help or localization strings.
//
// Discovery order (contract order B): pinned path, per-user install record
// (absolute only), Applications<exe>\shell\open\command, PATH + WinGet Links
// dirs (including .cmd/.bat/.ps1 shims), App Paths, Uninstall
// (InstallLocation combine + DisplayIcon exe match), Store execution alias
// (verified WindowsApps alias only; an exe-only package copy is listed but
// not callable) or a GUI AUMID identity for GuiClipboard assistants.
//
// Read-only by construction: file-existence probes, file stat/PE header
// reads, registry reads and path combines only. No process start, no
// clipboard access, no folder enumeration, no elevation, no service start.

import (
	"debug/pe"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"filedo/statedir"
)

// assistantKind is how a folder is handed to the assistant at explicit user
// action (FILEDO-0741 owns the handoff; discovery only labels it).
type assistantKind int

const (
	assistantTerminal     assistantKind = iota + 1 // working directory
	assistantGuiPathArg                            // documented folder-path CLI argument
	assistantGuiClipboard                          // direct launch + clipboard path
)

// knownAssistant is one verified catalog identity.
type knownAssistant struct {
	key                 string
	name                string
	kind                assistantKind
	exeNames            []string
	productIDs          []string
	packageNames        []string
	uninstallPrefixes   []string
	displayNamePrefixes []string
	storeAppID          string
}

// assistantCopy is one discovered executable (or AUMID identity) of an
// assistant, in contract order B.
type assistantCopy struct {
	path          string
	source        string
	callable      bool
	isShim        bool
	aumid         string
	version       string
	modTimeUnixNs int64
}

// Assistant discovery sources, one per contract order B step.
const (
	assistantSourcePinned       = "pinned"
	assistantSourceRecord       = "record"
	assistantSourceApplications = "applications"
	assistantSourcePath         = "path"
	assistantSourceAppPaths     = "apppaths"
	assistantSourceUninstall    = "uninstall"
	assistantSourceStore        = "store"
)

// maxAssistantCopies caps the copies kept per assistant after passive version
// selection chooses the winner across all sources.
const maxAssistantCopies = 4

// uninstallEntry is one Uninstall registry row: subkey, DisplayName,
// DisplayVersion, InstallLocation, DisplayIcon.
type uninstallEntry struct {
	key             string
	displayName     string
	displayVersion  string
	installLocation string
	displayIcon     string
}

// assistantStoreKey addresses one Store lookup: package prefix + exe name.
type assistantStoreKey struct {
	pkg string
	exe string
}

// assistantStoreCopy is one Store package hit: the exe inside the package,
// the verified execution alias (or "" when none belongs to it), and the
// passive package version parsed from PackageFullName.
type assistantStoreCopy struct {
	pkgPath   string
	aliasPath string
	version   string
}

// assistantStoreAumid is one Store AUMID identity with its passive package
// version parsed from PackageFullName.
type assistantStoreAumid struct {
	aumid   string
	version string
}

// assistantSources is the injectable discovery seam. Maps are keyed
// lower-cased; the self-test hands in fakes, the live Windows reader fills
// them from read-only registry and environment sources.
type assistantSources struct {
	pinned         map[string]string
	records        map[string]string
	recordVersions map[string]string
	applications   map[string]string
	pathDirs       []string
	winGetDirs     []string
	appPaths       map[string]string
	uninstall      []uninstallEntry
	store          map[assistantStoreKey]assistantStoreCopy
	storeCopies    map[assistantStoreKey][]assistantStoreCopy
	storeAumid     map[string]string
	storeAumids    map[string][]assistantStoreAumid
	versionReader  func(string) string
	fileModTime    func(string) (int64, bool)
}

// foundAssistant is one catalog identity with its discovered copies and the
// pin resolution. A stale pin is authoritative: InUse stays nil and StalePin
// reports it, with no silent fallback to another copy.
type foundAssistant struct {
	assistant knownAssistant
	copies    []assistantCopy
	inUse     *assistantCopy
	stalePin  bool
}

// installed reports whether a callable copy is selected for use.
func (f foundAssistant) installed() bool { return f.inUse != nil }

// knownAssistants lists the 12 verified identities from the canon overlay
// facts (sibling-app folder-context support matrix).
func knownAssistants() []knownAssistant {
	return []knownAssistant{
		{key: "claude", name: "Claude Code", kind: assistantTerminal,
			exeNames: []string{"claude.exe", "claude.cmd", "claude.bat", "claude.ps1"}},
		{key: "gemini", name: "Gemini CLI", kind: assistantTerminal,
			exeNames: []string{"gemini.exe", "gemini.cmd", "gemini.bat", "gemini.ps1"}},
		{key: "codex", name: "Codex CLI", kind: assistantTerminal,
			exeNames: []string{"codex.exe", "codex.cmd", "codex.bat", "codex.ps1"}},
		{key: "opencode", name: "OpenCode", kind: assistantTerminal,
			exeNames: []string{"opencode.exe", "opencode.cmd", "opencode.bat", "opencode.ps1"}},
		{key: "copilot", name: "GitHub Copilot CLI", kind: assistantTerminal,
			exeNames: []string{"copilot.exe", "copilot.cmd"}},
		{key: "code", name: "Visual Studio Code", kind: assistantGuiPathArg,
			exeNames:            []string{"code.exe", "code.cmd"},
			displayNamePrefixes: []string{"Visual Studio Code"}},
		{key: "code-insiders", name: "Visual Studio Code Insiders", kind: assistantGuiPathArg,
			exeNames:            []string{"code-insiders.exe", "code-insiders.cmd"},
			displayNamePrefixes: []string{"Visual Studio Code Insiders"}},
		{key: "cursor", name: "Cursor", kind: assistantGuiPathArg,
			exeNames:            []string{"cursor.exe", "cursor.cmd"},
			displayNamePrefixes: []string{"Cursor"}},
		{key: "windsurf", name: "Windsurf", kind: assistantGuiPathArg,
			exeNames:            []string{"windsurf.exe", "windsurf.cmd"},
			displayNamePrefixes: []string{"Windsurf"}},
		{key: "claude-desktop", name: "Claude Desktop", kind: assistantGuiClipboard,
			exeNames: []string{"claude-desktop.exe"}, packageNames: []string{"Claude_pzs8sxrjxfjjc"}, storeAppID: "Claude"},
		{key: "gemini-desktop", name: "Google Gemini desktop app", kind: assistantGuiClipboard,
			exeNames: []string{"Gemini.exe"}, uninstallPrefixes: []string{"Gemini"}, displayNamePrefixes: []string{"Gemini"}},
		{key: "copilot-desktop", name: "Microsoft Copilot", kind: assistantGuiClipboard,
			exeNames: []string{"Copilot.exe"}, packageNames: []string{"Microsoft.Copilot"}, storeAppID: "Copilot"},
	}
}

// assistantIsShim reports a documented command shim: npm-style CLIs resolve
// through .cmd/.bat/.ps1 copies started via their fixed system interpreter.
func assistantIsShim(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat", ".ps1":
		return true
	}
	return false
}

// assistantExpandWinEnv expands Windows-style %VAR% references using the
// process environment. Unknown %...% spans and Unix-style $VAR text pass
// through unchanged, matching .NET Environment.ExpandEnvironmentVariables.
func assistantExpandWinEnv(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '%' {
			end := strings.IndexByte(s[i+1:], '%')
			if end > 0 {
				name := s[i+1 : i+1+end]
				if val, ok := os.LookupEnv(name); ok {
					b.WriteString(val)
					i += end + 2
					continue
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// assistantStorePackageFamilyName derives <Name>_<PublisherId> from an MSIX
// PackageFullName (<Name>_<Version>_<Arch>_<ResourceId>_<PublisherId>).
func assistantStorePackageFamilyName(fullName string) string {
	trimmed := strings.TrimSpace(fullName)
	parts := strings.Split(trimmed, "_")
	if len(parts) < 2 || parts[0] == "" || parts[len(parts)-1] == "" {
		return ""
	}
	return parts[0] + "_" + parts[len(parts)-1]
}

// assistantStorePackageMatches matches an MSIX PackageFullName against either
// a PackageFamilyName (<Name>_<PublisherId>, e.g. Claude_pzs8sxrjxfjjc) or a
// bare package Name prefix (e.g. Microsoft.Copilot).
func assistantStorePackageMatches(fullName, spec string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return false
	}
	if strings.Contains(spec, "_") {
		family := assistantStorePackageFamilyName(fullName)
		return family != "" && strings.EqualFold(family, spec)
	}
	return len(fullName) > len(spec) && strings.EqualFold(fullName[:len(spec)+1], spec+"_")
}

// assistantCleanAbs trims quoting, expands Windows environment variables and
// accepts absolute paths only. A relative path is never a discovered copy.
func assistantCleanAbs(p string) (string, bool) {
	t := strings.Trim(strings.TrimSpace(assistantExpandWinEnv(p)), `"`)
	if t == "" || !filepath.IsAbs(t) {
		return "", false
	}
	return filepath.Clean(t), true
}

// assistantStorePackageVersion extracts the passive version segment from an
// MSIX PackageFullName (<Name>_<Version>_<Arch>_<ResourceId>_<PublisherId>).
func assistantStorePackageVersion(fullName string) string {
	parts := strings.Split(strings.TrimSpace(fullName), "_")
	if len(parts) < 2 {
		return ""
	}
	if _, ok := parseAssistantVersion(parts[1]); ok {
		return strings.TrimSpace(parts[1])
	}
	return ""
}

type assistantParsedVersion struct {
	parts []uint64
	pre   bool
}

// parseAssistantVersion parses a passive numeric version string (1..8 dot-
// separated decimal parts, optional leading v/V, optional -prerelease and
func parseAssistantVersion(raw string) (assistantParsedVersion, bool) {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && (s[0] == 'v' || s[0] == 'V') && s[1] >= '0' && s[1] <= '9' {
		s = s[1:]
	}
	if s == "" {
		return assistantParsedVersion{}, false
	}
	if plus := strings.IndexByte(s, '+'); plus >= 0 {
		s = s[:plus]
		if s == "" {
			return assistantParsedVersion{}, false
		}
	}
	pre := false
	if dash := strings.IndexByte(s, '-'); dash >= 0 {
		if dash+1 >= len(s) {
			return assistantParsedVersion{}, false
		}
		pre = true
		s = s[:dash]
		if s == "" {
			return assistantParsedVersion{}, false
		}
	}
	segs := strings.Split(s, ".")
	if len(segs) < 1 || len(segs) > 8 {
		return assistantParsedVersion{}, false
	}
	parts := make([]uint64, len(segs))
	for i, seg := range segs {
		if seg == "" {
			return assistantParsedVersion{}, false
		}
		for j := 0; j < len(seg); j++ {
			if seg[j] < '0' || seg[j] > '9' {
				return assistantParsedVersion{}, false
			}
		}
		v, err := strconv.ParseUint(seg, 10, 64)
		if err != nil {
			return assistantParsedVersion{}, false
		}
		parts[i] = v
	}
	return assistantParsedVersion{parts: parts, pre: pre}, true
}

// compareAssistantVersions compares two passive version strings: >0 when a>b,
// <0 when a<b, 0 when equal or both unparseable. Any parseable version ranks
// above an unparseable or missing one.
func compareAssistantVersions(a, b string) int {
	va, okA := parseAssistantVersion(a)
	vb, okB := parseAssistantVersion(b)
	switch {
	case !okA && !okB:
		return 0
	case okA && !okB:
		return 1
	case !okA && okB:
		return -1
	}
	maxLen := len(va.parts)
	if len(vb.parts) > maxLen {
		maxLen = len(vb.parts)
	}
	for i := 0; i < maxLen; i++ {
		var pa, pb uint64
		if i < len(va.parts) {
			pa = va.parts[i]
		}
		if i < len(vb.parts) {
			pb = vb.parts[i]
		}
		if pa > pb {
			return 1
		}
		if pa < pb {
			return -1
		}
	}
	if !va.pre && vb.pre {
		return 1
	}
	if va.pre && !vb.pre {
		return -1
	}
	return 0
}

type assistantPERsrcEntry struct {
	nameOrID     uint32
	offsetToData uint32
}

const (
	assistantPERsrcDirFlag   = 0x80000000
	assistantPERsrcVersionID = 16
	assistantPEMaxEntries    = 1024
	assistantPEMaxVersionLen = 65536
	assistantVSFixedSig      = 0xFEEF04BD
)

var assistantVSVersionInfoUTF16 = []byte{
	'V', 0, 'S', 0, '_', 0, 'V', 0, 'E', 0, 'R', 0, 'S', 0, 'I', 0,
	'O', 0, 'N', 0, '_', 0, 'I', 0, 'N', 0, 'F', 0, 'O', 0, 0, 0,
}

func assistantPEReadAtRVA(f *os.File, sections []*pe.Section, rva uint32, n int) ([]byte, bool) {
	if n <= 0 {
		return nil, false
	}
	for _, sec := range sections {
		if sec == nil || rva < sec.VirtualAddress {
			continue
		}
		rel := rva - sec.VirtualAddress
		if rel >= sec.Size {
			continue
		}
		avail := sec.Size - rel
		if uint32(n) > avail {
			n = int(avail)
		}
		buf := make([]byte, n)
		sr := io.NewSectionReader(f, int64(sec.Offset), int64(sec.Size))
		readN, err := sr.ReadAt(buf, int64(rel))
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, false
		}
		if readN == 0 {
			return nil, false
		}
		return buf[:readN], true
	}
	return nil, false
}

func assistantPEReadRsrcDir(sr *io.SectionReader, base, relOff uint32) ([]assistantPERsrcEntry, bool) {
	off := int64(base) + int64(relOff)
	var hdr [16]byte
	if _, err := sr.ReadAt(hdr[:], off); err != nil {
		return nil, false
	}
	named := int(binary.LittleEndian.Uint16(hdr[12:14]))
	ids := int(binary.LittleEndian.Uint16(hdr[14:16]))
	total := named + ids
	if total <= 0 || total > assistantPEMaxEntries {
		return nil, false
	}
	raw := make([]byte, total*8)
	if _, err := sr.ReadAt(raw, off+16); err != nil {
		return nil, false
	}
	out := make([]assistantPERsrcEntry, total)
	for i := 0; i < total; i++ {
		out[i] = assistantPERsrcEntry{
			nameOrID:     binary.LittleEndian.Uint32(raw[i*8 : i*8+4]),
			offsetToData: binary.LittleEndian.Uint32(raw[i*8+4 : i*8+8]),
		}
	}
	return out, true
}

// readPEVersionInfo passively extracts FileVersion (or ProductVersion when
// FileVersion is zero) from a PE executable's RT_VERSION VS_VERSIONINFO
// resource without executing the file. Non-PE or missing data returns "".
func readPEVersionInfo(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	pf, err := pe.NewFile(f)
	if err != nil {
		return ""
	}
	defer pf.Close()
	var rsrcDir pe.DataDirectory
	switch oh := pf.OptionalHeader.(type) {
	case *pe.OptionalHeader32:
		if len(oh.DataDirectory) <= pe.IMAGE_DIRECTORY_ENTRY_RESOURCE {
			return ""
		}
		rsrcDir = oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_RESOURCE]
	case *pe.OptionalHeader64:
		if len(oh.DataDirectory) <= pe.IMAGE_DIRECTORY_ENTRY_RESOURCE {
			return ""
		}
		rsrcDir = oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_RESOURCE]
	default:
		return ""
	}
	if rsrcDir.VirtualAddress == 0 || rsrcDir.Size == 0 {
		return ""
	}
	var rsrcSec *pe.Section
	for _, sec := range pf.Sections {
		if sec != nil && rsrcDir.VirtualAddress >= sec.VirtualAddress && rsrcDir.VirtualAddress-sec.VirtualAddress < sec.Size {
			rsrcSec = sec
			break
		}
	}
	if rsrcSec == nil {
		return ""
	}
	rsrcBase := rsrcDir.VirtualAddress - rsrcSec.VirtualAddress
	sr := io.NewSectionReader(f, int64(rsrcSec.Offset), int64(rsrcSec.Size))
	level1, ok := assistantPEReadRsrcDir(sr, rsrcBase, 0)
	if !ok {
		return ""
	}
	var verDirOff uint32
	foundVer := false
	for _, e := range level1 {
		if e.nameOrID == assistantPERsrcVersionID && e.offsetToData&assistantPERsrcDirFlag != 0 {
			verDirOff = e.offsetToData &^ assistantPERsrcDirFlag
			foundVer = true
			break
		}
	}
	if !foundVer {
		return ""
	}
	level2, ok := assistantPEReadRsrcDir(sr, rsrcBase, verDirOff)
	if !ok {
		return ""
	}
	var nameDirOff uint32
	foundName := false
	for _, e := range level2 {
		if e.offsetToData&assistantPERsrcDirFlag == 0 {
			continue
		}
		if !foundName {
			nameDirOff = e.offsetToData &^ assistantPERsrcDirFlag
			foundName = true
		}
		if e.nameOrID == 1 {
			nameDirOff = e.offsetToData &^ assistantPERsrcDirFlag
			break
		}
	}
	if !foundName {
		return ""
	}
	level3, ok := assistantPEReadRsrcDir(sr, rsrcBase, nameDirOff)
	if !ok {
		return ""
	}
	var dataEntryOff uint32
	foundData := false
	for _, e := range level3 {
		if e.offsetToData&assistantPERsrcDirFlag == 0 {
			dataEntryOff = e.offsetToData
			foundData = true
			break
		}
	}
	if !foundData {
		return ""
	}
	var dataEntry [16]byte
	if _, err := sr.ReadAt(dataEntry[:], int64(rsrcBase)+int64(dataEntryOff)); err != nil {
		return ""
	}
	dataRVA := binary.LittleEndian.Uint32(dataEntry[0:4])
	dataSize := binary.LittleEndian.Uint32(dataEntry[4:8])
	if dataRVA == 0 || dataSize < 92 {
		return ""
	}
	readLen := int(dataSize)
	if readLen > assistantPEMaxVersionLen {
		readLen = assistantPEMaxVersionLen
	}
	buf, ok := assistantPEReadAtRVA(f, pf.Sections, dataRVA, readLen)
	if !ok || len(buf) < 92 {
		return ""
	}
	if binary.LittleEndian.Uint16(buf[2:4]) < 52 {
		return ""
	}
	for i, b := range assistantVSVersionInfoUTF16 {
		if buf[6+i] != b {
			return ""
		}
	}
	if binary.LittleEndian.Uint32(buf[40:44]) != assistantVSFixedSig {
		return ""
	}
	fileMS := binary.LittleEndian.Uint32(buf[48:52])
	fileLS := binary.LittleEndian.Uint32(buf[52:56])
	if fileMS != 0 || fileLS != 0 {
		return fmt.Sprintf("%d.%d.%d.%d", fileMS>>16, fileMS&0xFFFF, fileLS>>16, fileLS&0xFFFF)
	}
	prodMS := binary.LittleEndian.Uint32(buf[56:60])
	prodLS := binary.LittleEndian.Uint32(buf[60:64])
	if prodMS != 0 || prodLS != 0 {
		return fmt.Sprintf("%d.%d.%d.%d", prodMS>>16, prodMS&0xFFFF, prodLS>>16, prodLS&0xFFFF)
	}
	return ""
}

// assistantDefaultModTime reads a file's last-write time passively without
// following WindowsApps reparse points.
func assistantDefaultModTime(path string) (int64, bool) {
	st, err := os.Lstat(path)
	if err != nil {
		return 0, false
	}
	if st.Mode()&os.ModeSymlink != 0 {
		st, err = os.Stat(path)
		if err != nil {
			return 0, false
		}
	}
	if st.IsDir() {
		return 0, false
	}
	return st.ModTime().UTC().UnixNano(), true
}

// selectAssistantWinner chooses the winning copy index and stale-pin flag.
// A present pin is authoritative (stalePin=true when no live pinned copy
// exists). Without a pin, the callable copy with the highest passive version
// wins; ties and unversioned copies preserve earliest contract source order
// (including Store execution alias before Store AUMID).
func selectAssistantWinner(copies []assistantCopy, hasPin bool) (int, bool) {
	if hasPin {
		for i := range copies {
			if copies[i].source == assistantSourcePinned {
				return i, false
			}
		}
		return -1, true
	}
	best := -1
	for i := range copies {
		if !copies[i].callable {
			continue
		}
		if best < 0 || compareAssistantVersions(copies[i].version, copies[best].version) > 0 {
			best = i
		}
	}
	return best, false
}

// copiesOfAssistant collects every copy of one assistant across all contract
// order B sources without early truncation, ranks passively via
// selectAssistantWinner, and caps the returned slice at maxAssistantCopies
// while retaining the winning copy. fileExists is the disk existence probe; a
// candidate beside a <name>.carried marker is never an installation.
func copiesOfAssistant(a knownAssistant, src assistantSources, fileExists func(string) bool) []assistantCopy {
	copies := []assistantCopy{}
	seen := map[string]int{}
	aumidIndex := map[string]int{}
	verReader := src.versionReader
	if verReader == nil {
		verReader = readPEVersionInfo
	}
	modTimeFn := src.fileModTime
	if modTimeFn == nil {
		modTimeFn = assistantDefaultModTime
	}
	add := func(path, source, metaVersion string, preferMeta, callable bool) {
		if strings.TrimSpace(path) == "" {
			return
		}
		full, ok := assistantCleanAbs(path)
		if !ok {
			return
		}
		key := strings.ToLower(full)
		metaTrim := strings.TrimSpace(metaVersion)
		if idx, dup := seen[key]; dup {
			if compareAssistantVersions(metaTrim, copies[idx].version) > 0 {
				copies[idx].version = metaTrim
			}
			return
		}
		if !fileExists(full) || siblingIsCarried(full, fileExists) {
			return
		}
		seen[key] = len(copies)
		isShim := assistantIsShim(full)
		peVer := ""
		if !isShim {
			peVer = strings.TrimSpace(verReader(full))
		}
		ver := ""
		if preferMeta {
			if _, ok := parseAssistantVersion(metaTrim); ok {
				ver = metaTrim
			} else if _, ok := parseAssistantVersion(peVer); ok {
				ver = peVer
			} else {
				ver = metaTrim
			}
		} else {
			if _, ok := parseAssistantVersion(peVer); ok {
				ver = peVer
			} else {
				ver = metaTrim
			}
		}
		mt, _ := modTimeFn(full)
		copies = append(copies, assistantCopy{
			path:          full,
			source:        source,
			callable:      callable,
			isShim:        isShim,
			version:       ver,
			modTimeUnixNs: mt,
		})
	}
	addAumid := func(aumid, version string) {
		trimmed := strings.TrimSpace(aumid)
		if trimmed == "" {
			return
		}
		ver := strings.TrimSpace(version)
		key := "aumid:" + strings.ToLower(trimmed)
		if idx, exists := aumidIndex[key]; exists {
			if compareAssistantVersions(ver, copies[idx].version) > 0 {
				copies[idx].version = ver
			}
			return
		}
		aumidIndex[key] = len(copies)
		copies = append(copies, assistantCopy{
			path:     trimmed,
			source:   assistantSourceStore,
			callable: true,
			aumid:    trimmed,
			version:  ver,
		})
	}
	hasPin := strings.TrimSpace(src.pinned[strings.ToLower(a.key)]) != ""
	if pin, ok := src.pinned[strings.ToLower(a.key)]; ok {
		add(pin, assistantSourcePinned, "", false, true)
	}
	for _, id := range a.productIDs {
		if rec := strings.TrimSpace(src.records[id]); rec != "" {
			if full, ok := assistantCleanAbs(rec); ok {
				add(full, assistantSourceRecord, src.recordVersions[id], true, true)
			}
		}
	}
	for _, exe := range a.exeNames {
		if open := strings.TrimSpace(src.applications[strings.ToLower(exe)]); open != "" {
			add(open, assistantSourceApplications, "", false, true)
		}
	}
	dirs := append(append([]string{}, src.pathDirs...), src.winGetDirs...)
	for _, d := range dirs {
		for _, exe := range a.exeNames {
			if strings.TrimSpace(d) == "" {
				continue
			}
			add(filepath.Join(assistantExpandWinEnv(strings.Trim(strings.TrimSpace(d), `"`)), exe), assistantSourcePath, "", false, true)
		}
	}
	for _, exe := range a.exeNames {
		if ap := strings.TrimSpace(src.appPaths[strings.ToLower(exe)]); ap != "" {
			add(ap, assistantSourceAppPaths, "", false, true)
		}
	}
	for _, e := range src.uninstall {
		byKey := false
		for _, p := range a.uninstallPrefixes {
			if p != "" && strings.HasPrefix(strings.ToLower(e.key), strings.ToLower(p)) {
				byKey = true
				break
			}
		}
		byName := false
		for _, p := range a.displayNamePrefixes {
			if p != "" && strings.HasPrefix(strings.ToLower(e.displayName), strings.ToLower(p)) {
				byName = true
				break
			}
		}
		if !byKey && !byName {
			continue
		}
		if strings.TrimSpace(e.installLocation) != "" {
			for _, exe := range a.exeNames {
				add(filepath.Join(assistantExpandWinEnv(strings.Trim(strings.TrimSpace(e.installLocation), `"`)), exe), assistantSourceUninstall, e.displayVersion, true, true)
			}
		}
		if icon := strings.Trim(strings.TrimSpace(strings.SplitN(e.displayIcon, ",", 2)[0]), `"`); icon != "" {
			for _, exe := range a.exeNames {
				if strings.EqualFold(filepath.Base(icon), exe) {
					add(icon, assistantSourceUninstall, e.displayVersion, true, true)
					break
				}
			}
		}
	}
	for _, pkg := range a.packageNames {
		sawPkgHit := false
		hasNonCarriedPkg := false
		for _, exe := range a.exeNames {
			key := assistantStoreKey{pkg: pkg, exe: exe}
			hits := append([]assistantStoreCopy(nil), src.storeCopies[key]...)
			if single, ok := src.store[key]; ok {
				dup := false
				for _, h := range hits {
					if strings.EqualFold(h.pkgPath, single.pkgPath) && strings.EqualFold(h.aliasPath, single.aliasPath) {
						dup = true
						break
					}
				}
				if !dup {
					hits = append(hits, single)
				}
			}
			for _, hit := range hits {
				sawPkgHit = true
				if strings.TrimSpace(hit.aliasPath) != "" {
					add(hit.aliasPath, assistantSourceStore, hit.version, true, true)
					if full, ok := assistantCleanAbs(hit.aliasPath); ok && !siblingIsCarried(full, fileExists) {
						hasNonCarriedPkg = true
					}
				} else {
					add(hit.pkgPath, assistantSourceStore, hit.version, true, false)
					carriedPkg := false
					if full, ok := assistantCleanAbs(hit.pkgPath); ok && siblingIsCarried(full, fileExists) {
						carriedPkg = true
					}
					if !carriedPkg {
						hasNonCarriedPkg = true
					}
				}
			}
		}
		if a.kind == assistantGuiClipboard && (!sawPkgHit || hasNonCarriedPkg) {
			for _, entry := range src.storeAumids[pkg] {
				addAumid(entry.aumid, entry.version)
			}
			if aumid := strings.TrimSpace(src.storeAumid[pkg]); aumid != "" {
				addAumid(aumid, "")
			}
		}
	}
	winnerIdx, _ := selectAssistantWinner(copies, hasPin)
	if len(copies) > maxAssistantCopies {
		if winnerIdx >= maxAssistantCopies {
			copies = append(copies[:maxAssistantCopies-1], copies[winnerIdx])
		} else {
			copies = copies[:maxAssistantCopies]
		}
	}
	return copies
}

// findAssistants resolves every catalog identity against the seam and applies
// pin precedence and passive version selection.
func findAssistants(list []knownAssistant, src assistantSources, fileExists func(string) bool) []foundAssistant {
	out := make([]foundAssistant, 0, len(list))
	for _, a := range list {
		found := foundAssistant{assistant: a}
		found.copies = copiesOfAssistant(a, src, fileExists)
		hasPin := strings.TrimSpace(src.pinned[strings.ToLower(a.key)]) != ""
		winnerIdx, stalePin := selectAssistantWinner(found.copies, hasPin)
		found.stalePin = stalePin
		if winnerIdx >= 0 && winnerIdx < len(found.copies) {
			found.inUse = &found.copies[winnerIdx]
		}
		out = append(out, found)
	}
	return out
}

// assistantCacheKey identifies a discovered non-APP-COMMANDS assistant copy
// strictly passively without cliVersion (SIBLING-INVOCATION 0.6 section 8
// item B.5).
type assistantCacheKey struct {
	Kind          string
	Path          string
	ModTimeUnixNs int64
	PackageFamily string
	AppID         string
	Version       string
}

func (k assistantCacheKey) String() string {
	if k.Kind == "aumid" {
		return "aumid|" + k.PackageFamily + "|" + k.AppID + "|" + k.Version
	}
	return "file|" + k.Path + "|" + strconv.FormatInt(k.ModTimeUnixNs, 10) + "|" + k.Version
}

func assistantCopyCacheKey(c assistantCopy) assistantCacheKey {
	if strings.TrimSpace(c.aumid) != "" {
		family, appID, _ := strings.Cut(strings.TrimSpace(c.aumid), "!")
		return assistantCacheKey{
			Kind:          "aumid",
			PackageFamily: strings.ToLower(strings.TrimSpace(family)),
			AppID:         strings.ToLower(strings.TrimSpace(appID)),
			Version:       strings.TrimSpace(c.version),
		}
	}
	return assistantCacheKey{
		Kind:          "file",
		Path:          strings.ToLower(c.path),
		ModTimeUnixNs: c.modTimeUnixNs,
		Version:       strings.TrimSpace(c.version),
	}
}

func (f foundAssistant) cacheKey() (assistantCacheKey, bool) {
	if f.inUse == nil {
		return assistantCacheKey{}, false
	}
	return assistantCopyCacheKey(*f.inUse), true
}

// assistantDiscoveryCache caches passive assistant discovery results across
// menu opens without requiring cliVersion or spawning probes.
type assistantDiscoveryCache struct {
	mu      sync.Mutex
	valid   bool
	keys    []string
	pinned  map[string]string
	results []foundAssistant
}

func (c *assistantDiscoveryCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.valid = false
	c.keys = nil
	c.pinned = nil
	c.results = nil
}

func normalizeAssistantPinnedMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		tk := strings.ToLower(strings.TrimSpace(k))
		tv := strings.TrimSpace(v)
		if tk != "" && tv != "" {
			out[tk] = tv
		}
	}
	return out
}

func equalAssistantStringMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || va != vb {
			return false
		}
	}
	return true
}

func cloneFoundAssistants(in []foundAssistant) []foundAssistant {
	out := make([]foundAssistant, len(in))
	for i, f := range in {
		cp := f
		if len(f.copies) > 0 {
			cp.copies = make([]assistantCopy, len(f.copies))
			copy(cp.copies, f.copies)
		}
		if f.inUse != nil {
			for j := range f.copies {
				if &f.copies[j] == f.inUse {
					cp.inUse = &cp.copies[j]
					break
				}
			}
			if cp.inUse == nil {
				v := *f.inUse
				cp.inUse = &v
			}
		}
		out[i] = cp
	}
	return out
}

// resolve returns cached discovery results when the catalog keys, pins, and
// resolved file existence/write times are unchanged; otherwise it reloads
// sources and refreshes the cache. The bool reports whether the call hit.
func (c *assistantDiscoveryCache) resolve(
	list []knownAssistant,
	pinned map[string]string,
	loadSources func(map[string]string) assistantSources,
	fileExists func(string) bool,
	fileModTime func(string) (int64, bool),
) ([]foundAssistant, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if fileModTime == nil {
		fileModTime = assistantDefaultModTime
	}
	normPinned := normalizeAssistantPinnedMap(pinned)
	keys := make([]string, len(list))
	for i, a := range list {
		keys[i] = strings.ToLower(a.key)
	}
	if c.valid && len(c.keys) == len(keys) && equalAssistantStringMaps(c.pinned, normPinned) {
		sameKeys := true
		for i := range keys {
			if c.keys[i] != keys[i] {
				sameKeys = false
				break
			}
		}
		if sameKeys {
			fresh := true
			for _, f := range c.results {
				if f.inUse != nil && f.inUse.aumid == "" {
					if !fileExists(f.inUse.path) || siblingIsCarried(f.inUse.path, fileExists) {
						fresh = false
						break
					}
					mt, ok := fileModTime(f.inUse.path)
					if !ok || mt != f.inUse.modTimeUnixNs {
						fresh = false
						break
					}
				}
				if f.stalePin {
					if pin := normPinned[strings.ToLower(f.assistant.key)]; pin != "" {
						if full, ok := assistantCleanAbs(pin); ok && fileExists(full) && !siblingIsCarried(full, fileExists) {
							fresh = false
							break
						}
					}
				}
			}
			if fresh {
				return cloneFoundAssistants(c.results), true
			}
		}
	}
	src := loadSources(normalizeAssistantPinnedMap(normPinned))
	src.pinned = normalizeAssistantPinnedMap(normPinned)
	src.fileModTime = fileModTime
	results := findAssistants(list, src, fileExists)
	c.valid = true
	c.keys = keys
	c.pinned = normPinned
	c.results = cloneFoundAssistants(results)
	return cloneFoundAssistants(results), false
}

// assistantPinnedFileName is the statedir file holding per-host assistant
// pins: host (lower-cased) -> assistant key (lower-cased) -> absolute path.
const assistantPinnedFileName = "assistants_pinned.json"

// assistantHostname is os.Hostname by default so tests can pin another host.
var assistantHostname = os.Hostname

// errAssistantNoHost is returned when the host name cannot be read.
var errAssistantNoHost = errors.New("cannot read the host name")

func assistantHostKey() (string, error) {
	h, err := assistantHostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return "", errAssistantNoHost
	}
	return strings.ToLower(strings.TrimSpace(h)), nil
}

// readAssistantPinned returns this host's pins; a missing or unreadable file
// pins nothing. Values stay verbatim: CopiesOf only accepts absolute,
// existing, non-carried paths, so a stale pin resolves as stale, never as a
// relative launch.
func readAssistantPinned() map[string]string {
	out := map[string]string{}
	host, err := assistantHostKey()
	if err != nil {
		return out
	}
	p, err := statedir.Path(assistantPinnedFileName)
	if err != nil {
		return out
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return out
	}
	var all map[string]map[string]string
	if err := json.Unmarshal(data, &all); err != nil {
		return out
	}
	for k, v := range all[host] {
		out[strings.ToLower(k)] = v
	}
	return out
}

// pinAssistant records (or, for an empty path, clears) this host's pin for
// one assistant key. Only an absolute path is stored; anything else removes
// the pin, so a relative path can never be launched from pin state.
func pinAssistant(key, path string) error {
	host, err := assistantHostKey()
	if err != nil {
		return err
	}
	p, err := statedir.Path(assistantPinnedFileName)
	if err != nil {
		return err
	}
	all := map[string]map[string]string{}
	if data, rerr := os.ReadFile(p); rerr == nil {
		_ = json.Unmarshal(data, &all)
	}
	m := all[host]
	if m == nil {
		m = map[string]string{}
		all[host] = m
	}
	t := strings.Trim(strings.TrimSpace(path), `"`)
	if t != "" {
		if _, ok := assistantCleanAbs(t); ok {
			m[strings.ToLower(key)] = t
		} else {
			delete(m, strings.ToLower(key))
		}
	} else {
		delete(m, strings.ToLower(key))
	}
	if len(m) == 0 {
		delete(all, host)
	}
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return statedir.WriteFileAtomic(p, data, 0o600)
}
