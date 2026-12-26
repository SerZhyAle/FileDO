package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

// The packaged first-level Explorer command (SP-0020) is a third codebase,
// shellext/FileDOShell.cpp, and it must run exactly the command lines the
// classic registration writes (SP-0020 section 3.1). These tests read its
// source, the way shell_contract_test.go reads the window program's, and hold
// it to fdsecMenuItems - the one table both mechanisms answer to.

var shellExtRow = regexp.MustCompile(`\{L"([^"]*)", L"([^"]*)", L"((?:[^"\\]|\\.)*)", (true|false), L"([^"]*)", (true|false), (IDS_[A-Z0-9_]+)\}`)

// cppUnescape undoes the only escapes the table uses: \" and \\.
func cppUnescape(s string) string {
	return strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(s)
}

func parseMenuStringIDs(t *testing.T, header string) (map[string]int, map[int]string) {
	t.Helper()
	defineRe := regexp.MustCompile(`(?m)^#define\s+(IDS_[A-Z0-9_]+)\s+(\d+)\s*$`)
	idByName := map[string]int{}
	nameByID := map[int]string{}
	for _, m := range defineRe.FindAllStringSubmatch(header, -1) {
		name := m[1]
		val := 0
		for _, ch := range m[2] {
			val = val*10 + int(ch-'0')
		}
		if val <= 0 || val > 65535 {
			t.Errorf("menu_strings.h: %s=%d is outside 1..65535", name, val)
		}
		if _, dup := idByName[name]; dup {
			t.Errorf("menu_strings.h: duplicate symbol %s", name)
		}
		if prev, dup := nameByID[val]; dup {
			t.Errorf("menu_strings.h: duplicate numeric ID %d (%s and %s)", val, prev, name)
		}
		idByName[name] = val
		nameByID[val] = name
	}
	return idByName, nameByID
}

func checkShellExtMenuTable(t *testing.T, src, beginMarker, endMarker string, idByName map[string]int, want []fdsecMenuItem) map[string]string {
	t.Helper()
	begin := strings.Index(src, beginMarker)
	end := strings.Index(src, endMarker)
	if begin < 0 || end < begin {
		t.Fatalf("FileDOShell.cpp has no %s / %s markers around its menu", beginMarker, endMarker)
	}
	rows := shellExtRow.FindAllStringSubmatch(src[begin:end], -1)
	if len(rows) != len(want) {
		t.Fatalf("FileDOShell.cpp (%s) has %d menu rows, classic registration has %d", beginMarker, len(rows), len(want))
	}
	resIDs := make(map[string]string, len(rows))
	for i, it := range want {
		r := rows[i]
		appliesTo := ""
		if r[6] == "true" {
			appliesTo = fdsecContainerAppliesTo
		}
		got := fdsecMenuItem{key: r[1], label: r[2], args: cppUnescape(r[3]), separator: r[4] == "true", icon: r[5], appliesTo: appliesTo, resID: idByName[r[7]]}
		if got != it {
			t.Errorf("%s row %d: FileDOShell.cpp has %+v, the classic registration has %+v", beginMarker, i, got, it)
		}
		resIDs[it.key] = r[7]
	}
	return resIDs
}

func TestShellExtMenuMatchesClassic(t *testing.T) {
	root := repoRoot(t)
	src := readSurface(t, root, filepath.Join("shellext", "FileDOShell.cpp"))
	idByName, _ := parseMenuStringIDs(t, readSurface(t, root, filepath.Join("shellext", "menu_strings.h")))
	checkShellExtMenuTable(t, src, "// BEGIN MENU TABLE", "// END MENU TABLE", idByName, fdsecMenuItems)

	// The suffix every command line ends in, and the group's label.
	wantSuffix := " " + fdsecPauseFlag + " " + fdsecNoHistoryFlag
	if !strings.Contains(src, `kSuffix[] = L"`+wantSuffix+`";`) {
		t.Errorf("FileDOShell.cpp's kSuffix is not %q", wantSuffix)
	}
	if !strings.Contains(src, `kGroupLabel[] = L"`+fdsecMenuGroupLabel+`";`) {
		t.Errorf("FileDOShell.cpp's kGroupLabel is not %q", fdsecMenuGroupLabel)
	}
	// The handler runs the package's own CLI; the classic entry runs the
	// registering exe, which is filedo.exe.
	if !strings.Contains(src, `kExeName[] = L"filedo.exe";`) {
		t.Error("FileDOShell.cpp does not launch filedo.exe")
	}
	// Container-only filtering inspects item paths with zero file I/O, using
	// SIGDN_FILESYSPATH rather than SIGDN_NORMALDISPLAY so hidden extensions
	// cannot suppress Unsecure entries on .fd-sec files.
	for _, needle := range []string{
		`kContainerExt[] = L"` + fdsecExtension + `";`,
		`entries_[index_].containerOnly`,
		`SelectionHasContainer(items) ? ECS_ENABLED : ECS_HIDDEN`,
		`kind_ == Entry || kind_ == Separator`,
		`GetDisplayName(SIGDN_FILESYSPATH, &path)`,
		`#include "menu_strings.h"`,
		`GetUserPreferredUILanguages`,
		`FindResourceExW`,
		`SizeofResource`,
		`LoadResource`,
		`LockResource`,
		`0x0409`,
		`0x0419`,
		`0x0422`,
		`0x0407`,
		`0x040C`,
	} {
		if !strings.Contains(src, needle) {
			t.Errorf("FileDOShell.cpp is missing shell-extension contract fragment %q", needle)
		}
	}
	if strings.Contains(src, "SIGDN_NORMALDISPLAY") {
		t.Error("FileDOShell.cpp must not use SIGDN_NORMALDISPLAY (drops extensions when Hide extensions is enabled)")
	}
	if regexp.MustCompile(`\bLoadString[WA]?\s*\(`).MatchString(src) {
		t.Error("FileDOShell.cpp must not call LoadString (pulls in user32.dll); use FindResourceExW/LoadResource/LockResource")
	}
}

func TestShellExtFolderMenuMatchesClassic(t *testing.T) {
	root := repoRoot(t)
	src := readSurface(t, root, filepath.Join("shellext", "FileDOShell.cpp"))
	idByName, _ := parseMenuStringIDs(t, readSurface(t, root, filepath.Join("shellext", "menu_strings.h")))
	checkShellExtMenuTable(t, src, "// BEGIN FOLDER MENU TABLE", "// END FOLDER MENU TABLE", idByName, fdsecFolderMenuItems)
}

// TestShellExtMenuStringsContract verifies the 5-locale RT_STRING resources in
// shellext/menu_strings.h and shellext/menu_strings.rc: valid UTF-8/UTF-16 text,
// unique frozen IDs, all 5 shipped FileDO UI languages complete, untranslated
// "File DO.." brand label excluded, and exact English parity with Go tables,
// FileDOShell.cpp, and FileDO.wxs.
func TestShellExtMenuStringsContract(t *testing.T) {
	root := repoRoot(t)
	header := readSurface(t, root, filepath.Join("shellext", "menu_strings.h"))
	rc := readSurface(t, root, filepath.Join("shellext", "menu_strings.rc"))
	cpp := readSurface(t, root, filepath.Join("shellext", "FileDOShell.cpp"))
	wxs := readSurface(t, root, filepath.Join("packaging", "wix", "FileDO.wxs"))

	if !utf8.ValidString(rc) {
		t.Fatal("shellext/menu_strings.rc is not valid UTF-8")
	}
	if !strings.Contains(rc, "#pragma code_page(65001)") {
		t.Error("shellext/menu_strings.rc is missing #pragma code_page(65001)")
	}
	if !strings.Contains(rc, `#include "menu_strings.h"`) {
		t.Error("shellext/menu_strings.rc does not include menu_strings.h")
	}

	idByName, _ := parseMenuStringIDs(t, header)

	cmdBlock := regexp.MustCompile(`(?s)<Component Id="CommanderFolderVerb".*?</Component>`).FindString(wxs)
	if cmdBlock == "" {
		t.Fatal("packaging/wix/FileDO.wxs: CommanderFolderVerb component not found")
	}
	wantCmdMui := shellMuiRef("[INSTALLFOLDER]"+shellMuiDLLName, idsCommanderOpen)
	cmdVerbs := regexp.MustCompile(`<RegistryValue Name="MUIVerb" Type="string" Value="([^"]+)"`).FindAllStringSubmatch(cmdBlock, -1)
	if len(cmdVerbs) != 3 {
		t.Errorf("packaging/wix/FileDO.wxs: CommanderFolderVerb has %d MUIVerb entries, want 3 (Directory, Directory\\Background, Drive)", len(cmdVerbs))
	}
	for i, m := range cmdVerbs {
		if m[1] != wantCmdMui {
			t.Errorf("packaging/wix/FileDO.wxs: CommanderFolderVerb MUIVerb #%d = %q, want %q", i+1, m[1], wantCmdMui)
		}
	}
	commanderLabel := shellLocalizedStrings["en"][idsCommanderOpen]

	fileRes := checkShellExtMenuTable(t, cpp, "// BEGIN MENU TABLE", "// END MENU TABLE", idByName, fdsecMenuItems)
	folderRes := checkShellExtMenuTable(t, cpp, "// BEGIN FOLDER MENU TABLE", "// END FOLDER MENU TABLE", idByName, fdsecFolderMenuItems)

	wantGoIDs := map[string]int{
		"IDS_MENU_SECURE":         idsMenuSecure,
		"IDS_MENU_SECURE_DEL":     idsMenuSecureDel,
		"IDS_MENU_SECURE_WIPE":    idsMenuSecureWipe,
		"IDS_MENU_SECURE_RENAME":  idsMenuSecureRename,
		"IDS_MENU_UNSECURE":       idsMenuUnsecure,
		"IDS_MENU_UNSECURE_DEL":   idsMenuUnsecureDel,
		"IDS_MENU_UNSECURE_START": idsMenuUnsecureStart,
		"IDS_MENU_WIPE":           idsMenuWipe,
		"IDS_MENU_CHECK":          idsMenuCheck,
		"IDS_MENU_INFO":           idsMenuInfo,
		"IDS_MENU_OPEN_ASSISTANT": idsMenuOpenAssistant,
		"IDS_FDSEC_TYPE":          idsFdsecType,
		"IDS_FDSEC_OPEN_VERB":     idsFdsecOpenVerb,
		"IDS_FDD_TYPE":            idsFddType,
		"IDS_FDD_MOUNT":           idsFddMount,
		"IDS_FDD_MOUNT_RO":        idsFddMountRO,
		"IDS_FDD_UNMOUNT":         idsFddUnmount,
		"IDS_FDD_INFO":            idsFddInfo,
		"IDS_FDD_VERIFY":          idsFddVerify,
		"IDS_FDD_COMPACT":         idsFddCompact,
		"IDS_FDD_PASSWORD":        idsFddPassword,
		"IDS_FDD_SEAL":            idsFddSeal,
		"IDS_FDD_EXPORT":          idsFddExport,
		"IDS_COMMANDER_OPEN":      idsCommanderOpen,
	}
	for sym, goID := range wantGoIDs {
		if hID, ok := idByName[sym]; !ok || hID != goID {
			t.Errorf("menu_strings.h %s = %d (present=%v), Go constant = %d", sym, hID, ok, goID)
		}
	}

	wantEn := map[string]string{
		"IDS_FDSEC_TYPE":      fdsecTypeLabel,
		"IDS_FDSEC_OPEN_VERB": fdsecOpenVerbLabel,
		"IDS_FDD_TYPE":        vdTypeLabel,
		"IDS_COMMANDER_OPEN":  commanderLabel,
	}
	for _, it := range fdsecMenuItems {
		sym := fileRes[it.key]
		if sym == "" {
			t.Errorf("FileDOShell.cpp: missing resource ID for %s", it.key)
			continue
		}
		wantEn[sym] = it.label
	}
	for _, it := range fdsecFolderMenuItems {
		sym := folderRes[it.key]
		if sym == "" {
			t.Errorf("FileDOShell.cpp: missing resource ID for folder %s", it.key)
			continue
		}
		wantEn[sym] = it.label
	}
	vdSymByKey := map[string]string{
		"mount":    "IDS_FDD_MOUNT",
		"mountro":  "IDS_FDD_MOUNT_RO",
		"unmount":  "IDS_FDD_UNMOUNT",
		"info":     "IDS_FDD_INFO",
		"verify":   "IDS_FDD_VERIFY",
		"compact":  "IDS_FDD_COMPACT",
		"password": "IDS_FDD_PASSWORD",
		"seal":     "IDS_FDD_SEAL",
		"export":   "IDS_FDD_EXPORT",
	}
	for _, v := range vdShellVerbs {
		sym := vdSymByKey[v.key]
		if sym == "" {
			t.Errorf("vdShellVerbs: unexpected verb key %q (update TestShellExtMenuStringsContract)", v.key)
			continue
		}
		wantEn[sym] = v.label
	}

	if len(idByName) != len(wantEn) {
		t.Errorf("menu_strings.h defines %d IDs, contract expects %d", len(idByName), len(wantEn))
	}
	for sym := range wantEn {
		if _, ok := idByName[sym]; !ok {
			t.Errorf("menu_strings.h is missing %s", sym)
		}
	}

	wantLocales := []string{
		"LANG_ENGLISH, SUBLANG_ENGLISH_US",
		"LANG_RUSSIAN, SUBLANG_RUSSIAN_RUSSIA",
		"LANG_UKRAINIAN, SUBLANG_UKRAINIAN_UKRAINE",
		"LANG_GERMAN, SUBLANG_GERMAN",
		"LANG_FRENCH, SUBLANG_FRENCH",
	}
	blockRe := regexp.MustCompile(`(?s)LANGUAGE\s+([A-Z_]+,\s*[A-Z_]+)\s+STRINGTABLE\s+BEGIN\s+(.*?)\s+END`)
	entryRe := regexp.MustCompile(`(?m)^\s*(IDS_[A-Z0-9_]+)\s+"((?:[^"]|"")*)"\s*$`)
	blocks := blockRe.FindAllStringSubmatch(rc, -1)
	if len(blocks) != len(wantLocales) {
		t.Fatalf("menu_strings.rc has %d STRINGTABLE blocks, want %d", len(blocks), len(wantLocales))
	}

	parsed := map[string]map[string]string{}
	for _, b := range blocks {
		loc := strings.Join(strings.Fields(b[1]), " ")
		if _, dup := parsed[loc]; dup {
			t.Errorf("menu_strings.rc: duplicate LANGUAGE block %s", loc)
			continue
		}
		entries := map[string]string{}
		for _, em := range entryRe.FindAllStringSubmatch(b[2], -1) {
			sym := em[1]
			text := strings.ReplaceAll(em[2], `""`, `"`)
			if _, dup := entries[sym]; dup {
				t.Errorf("menu_strings.rc [%s]: duplicate entry %s", loc, sym)
			}
			if strings.TrimSpace(text) == "" {
				t.Errorf("menu_strings.rc [%s]: empty entry %s", loc, sym)
			}
			if text == fdsecMenuGroupLabel {
				t.Errorf("menu_strings.rc [%s]: %s must not localize brand label %q", loc, sym, fdsecMenuGroupLabel)
			}
			if strings.Contains(text, "...") || strings.ContainsAny(text, "\u2013\u2014") {
				t.Errorf("menu_strings.rc [%s]: %s breaks house text style: %q", loc, sym, text)
			}
			for _, r := range text {
				if r == utf8.RuneError || (r >= 0xD800 && r <= 0xDFFF) {
					t.Errorf("menu_strings.rc [%s]: %s has invalid Unicode rune %U", loc, sym, r)
				}
			}
			_ = utf16.Encode([]rune(text))
			entries[sym] = text
		}
		parsed[loc] = entries
	}

	for _, loc := range wantLocales {
		entries, ok := parsed[loc]
		if !ok {
			t.Errorf("menu_strings.rc is missing LANGUAGE block %s", loc)
			continue
		}
		if len(entries) != len(idByName) {
			t.Errorf("menu_strings.rc [%s] has %d entries, want %d", loc, len(entries), len(idByName))
		}
		for sym := range idByName {
			if _, ok := entries[sym]; !ok {
				t.Errorf("menu_strings.rc [%s] is missing %s", loc, sym)
			}
		}
	}

	en := parsed["LANG_ENGLISH, SUBLANG_ENGLISH_US"]
	for sym, want := range wantEn {
		if got := en[sym]; got != want {
			t.Errorf("menu_strings.rc [en-US] %s = %q, want %q", sym, got, want)
		}
	}

	// Keep the embedded Go bare-exe fallback table identical to menu_strings.rc.
	localeMap := map[string]string{
		"en": "LANG_ENGLISH, SUBLANG_ENGLISH_US",
		"ru": "LANG_RUSSIAN, SUBLANG_RUSSIAN_RUSSIA",
		"uk": "LANG_UKRAINIAN, SUBLANG_UKRAINIAN_UKRAINE",
		"de": "LANG_GERMAN, SUBLANG_GERMAN",
		"fr": "LANG_FRENCH, SUBLANG_FRENCH",
	}
	if len(shellLocalizedStrings) != len(localeMap) {
		t.Errorf("shellLocalizedStrings has %d locales, want %d", len(shellLocalizedStrings), len(localeMap))
	}
	for lang, rcLoc := range localeMap {
		goTable, ok := shellLocalizedStrings[lang]
		if !ok {
			t.Errorf("shellLocalizedStrings missing locale %q", lang)
			continue
		}
		rcTable := parsed[rcLoc]
		if len(goTable) != len(rcTable) {
			t.Errorf("shellLocalizedStrings[%q] has %d entries, menu_strings.rc [%s] has %d", lang, len(goTable), rcLoc, len(rcTable))
		}
		for sym, id := range idByName {
			if got := goTable[id]; got != rcTable[sym] {
				t.Errorf("shellLocalizedStrings[%q][%d] (%s) = %q, menu_strings.rc = %q", lang, id, sym, got, rcTable[sym])
			}
		}
	}
}

func parseShellExtClsid(t *testing.T, src, symbol string) string {
	t.Helper()
	pattern := `//\s*\{([0-9A-Fa-f-]{36})\}\s*\r?\n\s*const CLSID ` + regexp.QuoteMeta(symbol) + ` = \{0x([0-9a-f]{8}), 0x([0-9a-f]{4}), 0x([0-9a-f]{4}), \{0x([0-9a-f]{2}), 0x([0-9a-f]{2}), 0x([0-9a-f]{2}), 0x([0-9a-f]{2}), 0x([0-9a-f]{2}), 0x([0-9a-f]{2}), 0x([0-9a-f]{2}), 0x([0-9a-f]{2})\}\};`
	m := regexp.MustCompile(pattern).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("FileDOShell.cpp: %s and its {GUID} comment are not in the expected shape", symbol)
	}
	comment := strings.ToUpper(m[1])
	fromBytes := strings.ToUpper(m[2] + "-" + m[3] + "-" + m[4] + "-" + m[5] + m[6] + "-" + m[7] + m[8] + m[9] + m[10] + m[11] + m[12])
	if comment != fromBytes {
		t.Fatalf("FileDOShell.cpp: %s comment says %s but the initializer is %s", symbol, comment, fromBytes)
	}
	return comment
}

// One CLSID per class, declared across the manifest verbs, surrogate COM
// classes, and the DLL source. build-msix.ps1 checks the packed manifest too;
// this catches drift before a package is built.
func TestShellExtClsidAgrees(t *testing.T) {
	root := repoRoot(t)
	src := readSurface(t, root, filepath.Join("shellext", "FileDOShell.cpp"))
	manifest := readSurface(t, root, filepath.Join("msix", "AppxManifest.xml"))

	fileClsid := parseShellExtClsid(t, src, "CLSID_FileDOCommand")
	folderClsid := parseShellExtClsid(t, src, "CLSID_FileDOFolderCommand")
	commanderClsid := parseShellExtClsid(t, src, "CLSID_FileDOCommanderCommand")
	if fileClsid != "7B369FE8-B2BC-41EA-AA71-5427ACAD6E8E" {
		t.Errorf("CLSID_FileDOCommand = %s, want frozen 7B369FE8-B2BC-41EA-AA71-5427ACAD6E8E", fileClsid)
	}
	if commanderClsid != "13E9F19E-AC2A-45F0-BBA6-96020B46920B" {
		t.Errorf("CLSID_FileDOCommanderCommand = %s, want frozen 13E9F19E-AC2A-45F0-BBA6-96020B46920B", commanderClsid)
	}
	if fileClsid == folderClsid || fileClsid == commanderClsid || folderClsid == commanderClsid {
		t.Fatalf("COM classes must use distinct CLSIDs: file=%s folder=%s commander=%s", fileClsid, folderClsid, commanderClsid)
	}

	if !strings.Contains(manifest, `xmlns:desktop10="http://schemas.microsoft.com/appx/manifest/desktop/windows10/10"`) {
		t.Error("msix/AppxManifest.xml is missing xmlns:desktop10 declaration")
	}
	ignorable := regexp.MustCompile(`IgnorableNamespaces="([^"]+)"`).FindStringSubmatch(manifest)
	if ignorable == nil || !regexp.MustCompile(`\bdesktop10\b`).MatchString(ignorable[1]) {
		t.Error("msix/AppxManifest.xml IgnorableNamespaces is missing desktop10")
	}
	if !strings.Contains(manifest, `MinVersion="10.0.18362.0"`) {
		t.Error("msix/AppxManifest.xml must preserve MinVersion=\"10.0.18362.0\"")
	}

	for _, c := range []struct {
		prefix, symbol, itemType, verbID, want string
	}{
		{"desktop5", "CLSID_FileDOCommand", "*", "FileDO", fileClsid},
		{"desktop5", "CLSID_FileDOFolderCommand", "Directory", "FileDOFolder", folderClsid},
		{"desktop5", "CLSID_FileDOCommanderCommand", "Directory", "FileDOCommander", commanderClsid},
		{"desktop5", "CLSID_FileDOCommanderCommand", `Directory\Background`, "FileDOCommanderBackground", commanderClsid},
		{"desktop10", "CLSID_FileDOCommanderCommand", "Drive", "FileDOCommanderDrive", commanderClsid},
	} {
		itemRe := regexp.MustCompile(`(?s)<` + c.prefix + `:ItemType Type="` + regexp.QuoteMeta(c.itemType) + `">(.*?)</` + c.prefix + `:ItemType>`)
		item := itemRe.FindStringSubmatch(manifest)
		if item == nil {
			t.Fatalf("msix/AppxManifest.xml does not declare %s:ItemType Type=%q", c.prefix, c.itemType)
		}
		verbRe := regexp.MustCompile(`<` + c.prefix + `:Verb Id="` + regexp.QuoteMeta(c.verbID) + `" Clsid="([0-9A-Fa-f-]{36})"`)
		verb := verbRe.FindStringSubmatch(item[1])
		if verb == nil {
			t.Fatalf("msix/AppxManifest.xml does not declare %s verb %s on Type=%q", c.symbol, c.verbID, c.itemType)
		}
		if strings.ToUpper(verb[1]) != c.want {
			t.Errorf("manifest %s verb CLSID %s differs from FileDOShell.cpp's %s", c.verbID, verb[1], c.want)
		}
		classRe := regexp.MustCompile(`<com:Class Id="` + regexp.QuoteMeta(c.want) + `" Path="FileDOShell\.dll" ThreadingModel="STA"`)
		if !classRe.MatchString(manifest) {
			t.Errorf("msix/AppxManifest.xml does not declare surrogate COM class %s for FileDOShell.dll", c.want)
		}
		if !strings.Contains(src, "if (clsid == "+c.symbol+")") {
			t.Errorf("FileDOShell.cpp DllGetClassObject does not dispatch %s", c.symbol)
		}
	}
}

// TestShellExtCommanderContract holds the top-level FileDO Commander COM class
// (FILEDO-0873) to its localized title, icon, site-resolution, launch, and
// kernel32/ole32-only import invariants.
func TestShellExtCommanderContract(t *testing.T) {
	root := repoRoot(t)
	src := readSurface(t, root, filepath.Join("shellext", "FileDOShell.cpp"))
	commanderLabel := shellLocalizedStrings["en"][idsCommanderOpen]

	for _, needle := range []string{
		`#include <ocidl.h>`,
		`#include <shlguid.h>`,
		`kCommanderExeName[] = L"filedo_commander.exe";`,
		`kCommanderLabel[] = L"` + commanderLabel + `";`,
		`kCommanderRegKey[] = L"Software\\FileDO";`,
		`kCommanderRegValue[] = L"CommanderPath";`,
		`class CommanderCommand final : public IExplorerCommand, public IObjectWithSite`,
		`riid == IID_IObjectWithSite`,
		`SetSite(IUnknown* pUnkSite)`,
		`GetSite(REFIID riid, void** ppvSite)`,
		`LoadStringFromLang(IDS_COMMANDER_OPEN, langId, name)`,
		`LoadStringFromLang(IDS_COMMANDER_OPEN, kLangEnUS, name)`,
		`GetFileAttributesW(path)`,
		`LoadLibraryW(L"advapi32.dll")`,
		`GetProcAddress(adv, "RegGetValueW")`,
		`RRF_RT_REG_SZ | RRF_SUBKEY_WOW6464KEY`,
		`ResolveCommanderExe(s)`,
		`s.Append(L",0")`,
		`ResolveCommanderExe(exe) ? ECS_ENABLED : ECS_HIDDEN`,
		`if (!ResolveCommanderExe(exe)) return S_OK;`,
		`IID_IServiceProvider`,
		`SID_STopLevelBrowser`,
		`IID_IShellBrowser`,
		`QueryActiveShellView`,
		`IID_IFolderView`,
		`GetFolder(IID_IShellItem`,
		`*flags = ECF_DEFAULT;`,
	} {
		if !strings.Contains(src, needle) {
			t.Errorf("FileDOShell.cpp is missing Commander contract fragment %q", needle)
		}
	}

	if regexp.MustCompile(`\b(IUnknown_QueryService|SHGetPathFromIDList|PathFileExists)\w*\s*\(`).MatchString(src) {
		t.Error("FileDOShell.cpp must not call IUnknown_QueryService, SHGetPathFromIDList, or PathFileExists (breaks kernel32/ole32-only imports)")
	}
	if regexp.MustCompile(`\bReg(GetValue|OpenKey|QueryValue)[A-Za-z]*\s*\(`).MatchString(src) {
		t.Error("FileDOShell.cpp must resolve RegGetValueW dynamically via LoadLibraryW/GetProcAddress, not import advapi32.dll statically")
	}
	launchBlock := regexp.MustCompile(`(?s)void LaunchCommander\(.*?\n\}`).FindString(src)
	if launchBlock == "" {
		t.Fatal("FileDOShell.cpp is missing LaunchCommander")
	}
	if strings.Contains(launchBlock, "CREATE_NEW_CONSOLE") || strings.Contains(launchBlock, "kSuffix") {
		t.Error("LaunchCommander must launch GUI filedo_commander.exe without CREATE_NEW_CONSOLE or kSuffix")
	}
}

// packagePublisherHash is Windows' publisher id: the first 8 bytes of the
// SHA-256 of the UTF-16LE publisher, read as 65 bits (a zero bit appended)
// and written as 13 base-32 digits.
func packagePublisherHash(publisher string) string {
	u := utf16.Encode([]rune(publisher))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	sum := sha256.Sum256(b)
	v := binary.BigEndian.Uint64(sum[:8])
	const alphabet = "0123456789abcdefghjkmnpqrstvwxyz"
	out := make([]byte, 13)
	for i := 0; i < 13; i++ {
		// Digit i is bits [60-5i, 65-5i) of v<<1, which is v shifted right
		// by 59-5i; only the last digit reaches the appended zero bit.
		shift := 59 - 5*i
		var d uint64
		if shift >= 0 {
			d = (v >> uint(shift)) & 31
		} else {
			d = (v << uint(-shift)) & 31
		}
		out[i] = alphabet[d]
	}
	return string(out)
}

// The families `fdsec register` checks for are derived, not remembered: the
// Store one from msix/identity.json, the test one from build-msix.ps1's fixed
// test identity. A family that drifted from its identity would make the
// stand-down look for a package that can never be installed.
func TestPackagedMenuFamiliesMatchTheIdentities(t *testing.T) {
	root := repoRoot(t)
	var id struct{ IdentityName, Publisher, PackageFamilyName string }
	if err := json.Unmarshal([]byte(readSurface(t, root, filepath.Join("msix", "identity.json"))), &id); err != nil {
		t.Fatalf("msix/identity.json: %v", err)
	}
	store := id.IdentityName + "_" + packagePublisherHash(id.Publisher)
	if store != id.PackageFamilyName {
		t.Fatalf("the publisher hash does not reproduce identity.json's own family (%s vs %s) - the hash is wrong, not the identity", store, id.PackageFamilyName)
	}

	script := readSurface(t, root, filepath.Join("msix", "build-msix.ps1"))
	name := regexp.MustCompile(`\$TestIdentity\s*=\s*"([^"]+)"`).FindStringSubmatch(script)
	pub := regexp.MustCompile(`\$TestPublisher\s*=\s*"([^"]+)"`).FindStringSubmatch(script)
	if name == nil || pub == nil {
		t.Fatal("build-msix.ps1 no longer declares $TestIdentity / $TestPublisher")
	}
	test := name[1] + "_" + packagePublisherHash(pub[1])

	want := []string{store, test}
	if strings.Join(fdsecPackagedMenuFamilies, ",") != strings.Join(want, ",") {
		t.Errorf("fdsecPackagedMenuFamilies is %v, the identities give %v", fdsecPackagedMenuFamilies, want)
	}
}

// TestShellExtSparseManifestContract holds packaging/wix/FileDOSparseManifest.xml
// and packaging/wix/build-sparse-msix.ps1 to parity with shellext/FileDOShell.cpp
// and msix/AppxManifest.xml (FILEDO-0880). The sparse desktop package carries
// only the Explorer menu (never .fd-sec or .fdd), so its identity stays distinct
// from the frozen Store identity SZA.FileDO and out of fdsecPackagedMenuFamilies.
func TestShellExtSparseManifestContract(t *testing.T) {
	root := repoRoot(t)
	cpp := readSurface(t, root, filepath.Join("shellext", "FileDOShell.cpp"))
	sparse := readSurface(t, root, filepath.Join("packaging", "wix", "FileDOSparseManifest.xml"))
	packScript := readSurface(t, root, filepath.Join("packaging", "wix", "build-sparse-msix.ps1"))
	buildPs1 := readSurface(t, root, "build.ps1")
	releaseYml := readSurface(t, root, filepath.Join(".github", "workflows", "release.yml"))
	msixScript := readSurface(t, root, filepath.Join("msix", "build-msix.ps1"))

	var storeID struct{ IdentityName, Publisher, PackageFamilyName string }
	if err := json.Unmarshal([]byte(readSurface(t, root, filepath.Join("msix", "identity.json"))), &storeID); err != nil {
		t.Fatalf("msix/identity.json: %v", err)
	}
	testMatch := regexp.MustCompile(`\$TestIdentity\s*=\s*"([^"]+)"`).FindStringSubmatch(msixScript)
	if testMatch == nil {
		t.Fatal("msix/build-msix.ps1 no longer declares $TestIdentity")
	}

	const wantOID = "OID.2.25.311729368913984317654407730594956997722=1"
	const wantPub = "CN=Serhii Zhyhunenko, " + wantOID
	const desktop10NS = "http://schemas.microsoft.com/appx/manifest/desktop/windows10/10"
	const uap10NS = "http://schemas.microsoft.com/appx/manifest/uap/windows10/10"

	type xmlVerb struct {
		ID    string `xml:"Id,attr"`
		Clsid string `xml:"Clsid,attr"`
	}
	type xmlItemType struct {
		XMLName xml.Name
		Type    string    `xml:"Type,attr"`
		Verbs   []xmlVerb `xml:"Verb"`
	}
	type xmlComClass struct {
		ID             string `xml:"Id,attr"`
		Path           string `xml:"Path,attr"`
		ThreadingModel string `xml:"ThreadingModel,attr"`
	}
	type xmlExtension struct {
		Category string `xml:"Category,attr"`
		Menus    struct {
			Items []xmlItemType `xml:",any"`
		} `xml:"FileExplorerContextMenus"`
		ComServer struct {
			Surrogate struct {
				Classes []xmlComClass `xml:"Class"`
			} `xml:"SurrogateServer"`
		} `xml:"ComServer"`
	}
	var doc struct {
		Ignorable string `xml:"IgnorableNamespaces,attr"`
		Identity  struct {
			Name      string `xml:"Name,attr"`
			Publisher string `xml:"Publisher,attr"`
			Version   string `xml:"Version,attr"`
			Arch      string `xml:"ProcessorArchitecture,attr"`
		} `xml:"Identity"`
		Properties struct {
			AllowExternal string `xml:"http://schemas.microsoft.com/appx/manifest/uap/windows10/10 AllowExternalContent"`
		} `xml:"Properties"`
		Resources []struct {
			Language string `xml:"Language,attr"`
		} `xml:"Resources>Resource"`
		TDF []struct {
			Name       string `xml:"Name,attr"`
			MinVersion string `xml:"MinVersion,attr"`
		} `xml:"Dependencies>TargetDeviceFamily"`
		Capabilities struct {
			Items []struct {
				XMLName xml.Name
				Name    string `xml:"Name,attr"`
			} `xml:",any"`
		} `xml:"Capabilities"`
		Applications []struct {
			Executable     string `xml:"Executable,attr"`
			EntryPoint     string `xml:"EntryPoint,attr"`
			VisualElements struct {
				AppListEntry string `xml:"AppListEntry,attr"`
			} `xml:"VisualElements"`
			Extensions []xmlExtension `xml:"Extensions>Extension"`
		} `xml:"Applications>Application"`
	}
	if err := xml.Unmarshal([]byte(sparse), &doc); err != nil {
		t.Fatalf("packaging/wix/FileDOSparseManifest.xml invalid XML: %v", err)
	}

	if doc.Identity.Name != "SZA.FileDO.DesktopShell" {
		t.Errorf("sparse Identity Name = %q, want SZA.FileDO.DesktopShell", doc.Identity.Name)
	}
	if strings.EqualFold(doc.Identity.Name, storeID.IdentityName) || strings.EqualFold(doc.Identity.Name, testMatch[1]) {
		t.Errorf("sparse Identity Name %q collides with Store/LocalTest identity", doc.Identity.Name)
	}
	if doc.Identity.Publisher != wantPub {
		t.Errorf("sparse Identity Publisher = %q, want %q", doc.Identity.Publisher, wantPub)
	}
	if !strings.Contains(doc.Identity.Publisher, wantOID) {
		t.Errorf("sparse Identity Publisher is missing unsigned sparse OID %s", wantOID)
	}
	if doc.Identity.Version != "{{VERSION}}" {
		t.Errorf("sparse Identity Version = %q, want {{VERSION}} template placeholder", doc.Identity.Version)
	}
	if doc.Identity.Arch != "x64" {
		t.Errorf("sparse ProcessorArchitecture = %q, want x64", doc.Identity.Arch)
	}
	if doc.Properties.AllowExternal != "true" {
		t.Errorf("sparse uap10:AllowExternalContent = %q, want \"true\"", doc.Properties.AllowExternal)
	}

	sparseFamily := doc.Identity.Name + "_" + packagePublisherHash(doc.Identity.Publisher)
	for _, fam := range fdsecPackagedMenuFamilies {
		if strings.EqualFold(fam, sparseFamily) {
			t.Errorf("fdsecPackagedMenuFamilies must not include sparse desktop family %s (it does not declare .fd-sec or .fdd)", sparseFamily)
		}
	}

	if !strings.Contains(sparse, `xmlns:desktop10="`+desktop10NS+`"`) {
		t.Error("FileDOSparseManifest.xml is missing xmlns:desktop10 declaration")
	}
	if !strings.Contains(sparse, `xmlns:uap10="`+uap10NS+`"`) {
		t.Error("FileDOSparseManifest.xml is missing xmlns:uap10 declaration")
	}
	ignorable := strings.Fields(" " + doc.Ignorable + " ")
	for _, reqNS := range []string{"desktop10", "uap10"} {
		found := false
		for _, n := range ignorable {
			if n == reqNS {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("FileDOSparseManifest.xml IgnorableNamespaces %q is missing %s", doc.Ignorable, reqNS)
		}
	}

	if len(doc.TDF) != 1 || doc.TDF[0].Name != "Windows.Desktop" || doc.TDF[0].MinVersion != "10.0.19041.0" {
		t.Errorf("sparse TargetDeviceFamily = %+v, want Windows.Desktop MinVersion=10.0.19041.0", doc.TDF)
	}
	gotLangs := make([]string, 0, len(doc.Resources))
	for _, r := range doc.Resources {
		gotLangs = append(gotLangs, r.Language)
	}
	if strings.Join(gotLangs, ",") != "en-us,ru,uk,de,fr" {
		t.Errorf("sparse Resource languages = %q, want en-us,ru,uk,de,fr", strings.Join(gotLangs, ","))
	}
	if len(doc.Capabilities.Items) != 1 || doc.Capabilities.Items[0].Name != "runFullTrust" {
		t.Errorf("sparse Capabilities = %+v, want exactly runFullTrust", doc.Capabilities.Items)
	}
	if len(doc.Applications) != 1 {
		t.Fatalf("sparse manifest has %d Applications, want 1", len(doc.Applications))
	}
	app := doc.Applications[0]
	if app.Executable != "filedo.exe" || app.EntryPoint != "Windows.FullTrustApplication" || app.VisualElements.AppListEntry != "none" {
		t.Errorf("sparse Application shape = %+v, want filedo.exe / Windows.FullTrustApplication / AppListEntry=none", app)
	}
	for _, forbidden := range []string{"windows.fileTypeAssociation", "windows.appExecutionAlias", "windows.startupTask"} {
		if strings.Contains(sparse, forbidden) {
			t.Errorf("FileDOSparseManifest.xml must not declare %s (owned by MSI/Store)", forbidden)
		}
	}

	fileClsid := parseShellExtClsid(t, cpp, "CLSID_FileDOCommand")
	folderClsid := parseShellExtClsid(t, cpp, "CLSID_FileDOFolderCommand")
	commanderClsid := parseShellExtClsid(t, cpp, "CLSID_FileDOCommanderCommand")

	gotClasses := map[string]xmlComClass{}
	gotVerbs := map[string]string{}
	for _, ext := range app.Extensions {
		switch ext.Category {
		case "windows.comServer":
			for _, c := range ext.ComServer.Surrogate.Classes {
				id := strings.ToUpper(c.ID)
				if _, dup := gotClasses[id]; dup {
					t.Errorf("sparse manifest duplicates COM class %s", id)
				}
				if c.Path != "FileDOShell.dll" || c.ThreadingModel != "STA" {
					t.Errorf("sparse COM class %s = %+v, want FileDOShell.dll / STA", id, c)
				}
				gotClasses[id] = c
			}
		case "windows.fileExplorerContextMenus":
			for _, it := range ext.Menus.Items {
				for _, v := range it.Verbs {
					key := it.XMLName.Space + "|" + it.Type + "|" + v.ID
					gotVerbs[key] = strings.ToUpper(v.Clsid)
				}
			}
		}
	}
	if len(gotClasses) != 3 {
		t.Errorf("sparse manifest declares %d COM classes, want 3", len(gotClasses))
	}
	for _, wantID := range []string{fileClsid, folderClsid, commanderClsid} {
		if _, ok := gotClasses[wantID]; !ok {
			t.Errorf("sparse manifest is missing surrogate COM class %s", wantID)
		}
	}

	const desktop5NS = "http://schemas.microsoft.com/appx/manifest/desktop/windows10/5"
	wantVerbs := map[string]string{
		desktop5NS + "|*|FileDO":                                       fileClsid,
		desktop5NS + "|Directory|FileDOFolder":                         folderClsid,
		desktop5NS + "|Directory|FileDOCommander":                      commanderClsid,
		desktop5NS + `|Directory\Background|FileDOCommanderBackground`: commanderClsid,
		desktop10NS + "|Drive|FileDOCommanderDrive":                    commanderClsid,
	}
	if len(gotVerbs) != len(wantVerbs) {
		t.Errorf("sparse manifest declares %d verbs (%v), want %d", len(gotVerbs), gotVerbs, len(wantVerbs))
	}
	for key, wantClsid := range wantVerbs {
		if gotClsid, ok := gotVerbs[key]; !ok || gotClsid != wantClsid {
			t.Errorf("sparse verb %s = %q (present=%v), want %s", key, gotClsid, ok, wantClsid)
		}
	}

	for _, needle := range []string{"FileDOSparseManifest.xml", "pack /o /nv", wantOID} {
		if !strings.Contains(packScript, needle) {
			t.Errorf("packaging/wix/build-sparse-msix.ps1 is missing %q", needle)
		}
	}
	if !strings.Contains(buildPs1, `packaging\wix\build-sparse-msix.ps1`) {
		t.Error("build.ps1 does not invoke packaging\\wix\\build-sparse-msix.ps1")
	}
	if !strings.Contains(releaseYml, `packaging\wix\build-sparse-msix.ps1`) {
		t.Error(".github/workflows/release.yml does not invoke packaging\\wix\\build-sparse-msix.ps1")
	}
}

// TestSparseMsixMsiLifecycleContract holds packaging/wix/FileDO.wxs and
// packaging/wix/register-sparse-msix.ps1 to the desktop sparse-MSIX staging
// and elevated per-user lifecycle contract (FILEDO-0881).
func TestSparseMsixMsiLifecycleContract(t *testing.T) {
	root := repoRoot(t)
	wxs := readSurface(t, root, filepath.Join("packaging", "wix", "FileDO.wxs"))
	helper := readSurface(t, root, filepath.Join("packaging", "wix", "register-sparse-msix.ps1"))

	type wxsFile struct {
		ID      string `xml:"Id,attr"`
		Source  string `xml:"Source,attr"`
		KeyPath string `xml:"KeyPath,attr"`
	}
	type wxsComp struct {
		ID    string    `xml:"Id,attr"`
		GUID  string    `xml:"Guid,attr"`
		Files []wxsFile `xml:"File"`
	}
	type wxsCA struct {
		ID          string `xml:"Id,attr"`
		BinaryRef   string `xml:"BinaryRef,attr"`
		DllEntry    string `xml:"DllEntry,attr"`
		Execute     string `xml:"Execute,attr"`
		Impersonate string `xml:"Impersonate,attr"`
		Return      string `xml:"Return,attr"`
	}
	type wxsSetProp struct {
		ID        string `xml:"Id,attr"`
		Value     string `xml:"Value,attr"`
		Before    string `xml:"Before,attr"`
		Sequence  string `xml:"Sequence,attr"`
		Condition string `xml:"Condition,attr"`
	}
	type wxsSeqCustom struct {
		Action    string `xml:"Action,attr"`
		Before    string `xml:"Before,attr"`
		After     string `xml:"After,attr"`
		Condition string `xml:"Condition,attr"`
	}
	var doc struct {
		Package struct {
			CustomActions []wxsCA      `xml:"CustomAction"`
			SetProperties []wxsSetProp `xml:"SetProperty"`
			Seq           struct {
				Customs []wxsSeqCustom `xml:"Custom"`
			} `xml:"InstallExecuteSequence"`
		} `xml:"Package"`
		Fragments []struct {
			Components []wxsComp `xml:"Component"`
			Groups     []struct {
				ID         string    `xml:"Id,attr"`
				Components []wxsComp `xml:"Component"`
			} `xml:"ComponentGroup"`
		} `xml:"Fragment"`
	}
	if err := xml.Unmarshal([]byte(wxs), &doc); err != nil {
		t.Fatalf("packaging/wix/FileDO.wxs invalid XML: %v", err)
	}

	guidRe := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	seenGUID := map[string]string{}
	fileDOFiles := map[string]wxsComp{}
	for _, f := range doc.Fragments {
		for _, c := range f.Components {
			g := strings.ToLower(strings.TrimSpace(c.GUID))
			if g != "" && g != "*" {
				if prev, dup := seenGUID[g]; dup {
					t.Errorf("components %s and %s share GUID %s", prev, c.ID, g)
				}
				seenGUID[g] = c.ID
			}
		}
		for _, g := range f.Groups {
			for _, c := range g.Components {
				gv := strings.ToLower(strings.TrimSpace(c.GUID))
				if gv != "" && gv != "*" {
					if prev, dup := seenGUID[gv]; dup {
						t.Errorf("components %s and %s share GUID %s", prev, c.ID, gv)
					}
					seenGUID[gv] = c.ID
				}
				if g.ID == "FileDOFiles" {
					fileDOFiles[c.ID] = c
				}
			}
		}
	}

	for _, want := range []struct {
		id, guid, source string
	}{
		{"FileDOShellSparseMsix", "d5071d56-c20f-4254-b13d-8b7e7eb6e78b", `$(var.StageDir)\FileDOShellSparse.msix`},
		{"SparseMsixRegisterScript", "b355ec77-fdaa-4014-b45d-9f80350f336f", `$(sys.SOURCEFILEDIR)register-sparse-msix.ps1`},
	} {
		comp, ok := fileDOFiles[want.id]
		if !ok {
			t.Errorf("FileDOFiles is missing component %s", want.id)
			continue
		}
		if !guidRe.MatchString(comp.GUID) || strings.ToLower(comp.GUID) != want.guid {
			t.Errorf("component %s GUID = %q, want permanent %s", want.id, comp.GUID, want.guid)
		}
		if len(comp.Files) != 1 || comp.Files[0].Source != want.source || comp.Files[0].KeyPath != "yes" {
			t.Errorf("component %s Files = %+v, want single KeyPath File Source=%q", want.id, comp.Files, want.source)
		}
	}

	caMap := map[string]wxsCA{}
	for _, ca := range doc.Package.CustomActions {
		caMap[ca.ID] = ca
	}
	spMap := map[string]wxsSetProp{}
	for _, sp := range doc.Package.SetProperties {
		spMap[sp.ID] = sp
	}
	seqMap := map[string]wxsSeqCustom{}
	for _, s := range doc.Package.Seq.Customs {
		seqMap[s.Action] = s
	}

	for _, id := range []string{"SparseMsixRegister", "SparseMsixRemoveOnChange", "SparseMsixUnregister"} {
		ca, ok := caMap[id]
		if !ok {
			t.Errorf("FileDO.wxs is missing CustomAction %s", id)
			continue
		}
		if ca.BinaryRef != "Wix4UtilCA_X64" || ca.DllEntry != "WixQuietExec64" {
			t.Errorf("CustomAction %s must use Wix4UtilCA_X64/WixQuietExec64, got %+v", id, ca)
		}
		if ca.Execute != "deferred" || ca.Impersonate != "yes" || ca.Return != "ignore" {
			t.Errorf("CustomAction %s must be deferred, Impersonate=yes, Return=ignore; got %+v", id, ca)
		}
		sp, hasSP := spMap[id]
		if !hasSP || sp.Before != id || sp.Sequence != "execute" {
			t.Errorf("SetProperty %s = %+v (present=%v), want Before=%s Sequence=execute", id, sp, hasSP, id)
		}
		seq, hasSeq := seqMap[id]
		if !hasSeq {
			t.Errorf("InstallExecuteSequence is missing Custom Action=%s", id)
			continue
		}
		if sp.Condition != seq.Condition {
			t.Errorf("%s SetProperty condition %q differs from InstallExecuteSequence condition %q", id, sp.Condition, seq.Condition)
		}
	}

	regSP := spMap["SparseMsixRegister"]
	if !strings.Contains(regSP.Value, `-ExternalLocation "[INSTALLFOLDER]."`) {
		t.Errorf("SparseMsixRegister must pass -ExternalLocation \"[INSTALLFOLDER].\" to avoid trailing backslash quote escape; got %q", regSP.Value)
	}
	if !strings.Contains(regSP.Value, `-PackagePath "[INSTALLFOLDER]FileDOShellSparse.msix"`) || !strings.Contains(regSP.Value, "-Action Register") {
		t.Errorf("SparseMsixRegister command line missing expected flags: %q", regSP.Value)
	}
	if seqMap["SparseMsixRegister"].After != "WriteRegistryValues" {
		t.Errorf("SparseMsixRegister After = %q, want WriteRegistryValues", seqMap["SparseMsixRegister"].After)
	}
	if seqMap["SparseMsixRemoveOnChange"].After != "SparseMsixRegister" || !strings.Contains(seqMap["SparseMsixRemoveOnChange"].Condition, "WIX_UPGRADE_DETECTED") {
		t.Errorf("SparseMsixRemoveOnChange scheduling/condition invalid: %+v", seqMap["SparseMsixRemoveOnChange"])
	}
	if seqMap["SparseMsixUnregister"].Before != "RemoveFiles" || !strings.Contains(seqMap["SparseMsixUnregister"].Condition, "NOT UPGRADINGPRODUCTCODE") {
		t.Errorf("SparseMsixUnregister scheduling/condition invalid: %+v", seqMap["SparseMsixUnregister"])
	}

	for _, forbidden := range []string{`LocalMachine\Root`, "CertMgr", "certutil", "Import-Certificate", "TrustedPeople"} {
		if strings.Contains(strings.ToLower(wxs), strings.ToLower(forbidden)) || strings.Contains(strings.ToLower(helper), strings.ToLower(forbidden)) {
			t.Errorf("sparse MSIX lifecycle must never install certificates (%q found)", forbidden)
		}
	}
	for _, needle := range []string{
		"#Requires -Version 5.1",
		"CurrentBuildNumber",
		"-lt 22000",
		"S-1-5-18",
		"WindowsBuiltInRole]::Administrator",
		"'SZA.FileDO'",
		"'SZA.FileDO.DesktopShell'",
		"-AllowUnsigned",
		"-ForceUpdateFromAnyVersion",
		"Remove-AppxPackage",
	} {
		if !strings.Contains(helper, needle) {
			t.Errorf("packaging/wix/register-sparse-msix.ps1 is missing %q", needle)
		}
	}
}
