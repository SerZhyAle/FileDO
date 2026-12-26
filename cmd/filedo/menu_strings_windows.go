//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Frozen Win32 STRINGTABLE resource IDs matching shellext/menu_strings.h
// (FILEDO-0868 / FILEDO-0869). Never renumber a shipped ID.
const (
	idsMenuSecure        = 101
	idsMenuSecureDel     = 102
	idsMenuSecureWipe    = 103
	idsMenuSecureRename  = 104
	idsMenuUnsecure      = 105
	idsMenuUnsecureDel   = 106
	idsMenuUnsecureStart = 107
	idsMenuWipe          = 108
	idsMenuCheck         = 109
	idsMenuInfo          = 110

	idsMenuOpenAssistant = 201

	idsFdsecType     = 301
	idsFdsecOpenVerb = 302

	idsFddType     = 401
	idsFddMount    = 402
	idsFddMountRO  = 403
	idsFddUnmount  = 404
	idsFddInfo     = 405
	idsFddVerify   = 406
	idsFddCompact  = 407
	idsFddPassword = 408
	idsFddSeal     = 409
	idsFddExport   = 410

	idsCommanderOpen = 501
)

const (
	shellMuiDLLName         = "FileDOShell.dll"
	shellSettingsKeyDefault = `Software\FileDO`
	shellGuiLangValue       = "GuiLang"
	// Test seams mirroring FILEDO_FDSEC_REG_ROOT / FILEDO_FDSEC_PACKAGED_MENU so
	// registration tests stay deterministic regardless of the host PC's GuiLang
	// or Windows UI language while still exercising real HKCU GuiLang reads.
	shellSettingsKeyEnv = "FILEDO_FDSEC_SETTINGS_KEY"
	shellUILangEnv      = "FILEDO_FDSEC_UI_LANG"
)

// shellLocalizedStrings mirrors shellext/menu_strings.rc for bare-exe channels
// where FileDOShell.dll is absent beside filedo.exe (e.g. `go install`).
// TestShellExtMenuStringsContract holds every locale and ID equal to the .rc.
var shellLocalizedStrings = map[string]map[int]string{
	"en": {
		idsMenuSecure:        "Secure",
		idsMenuSecureDel:     "Secure and delete original",
		idsMenuSecureWipe:    "Secure and wipe original",
		idsMenuSecureRename:  "Secure with a random name",
		idsMenuUnsecure:      "Unsecure",
		idsMenuUnsecureDel:   "Unsecure and delete container",
		idsMenuUnsecureStart: "Unsecure and start",
		idsMenuWipe:          "Wipe this file",
		idsMenuCheck:         "Check this file",
		idsMenuInfo:          "Info",
		idsMenuOpenAssistant: "Open in AI assistant",
		idsFdsecType:         "FileDO secure container",
		idsFdsecOpenVerb:     "Unsecure and start with FileDO",
		idsFddType:           "FileDO disk container",
		idsFddMount:          "Mount with FileDO",
		idsFddMountRO:        "Mount read-only",
		idsFddUnmount:        "Unmount",
		idsFddInfo:           "Information",
		idsFddVerify:         "Verify",
		idsFddCompact:        "Compact",
		idsFddPassword:       "Change password",
		idsFddSeal:           "Seal",
		idsFddExport:         "Export",
		idsCommanderOpen:     "Open in FileDO Commander",
	},
	"ru": {
		idsMenuSecure:        "Защитить",
		idsMenuSecureDel:     "Защитить и удалить оригинал",
		idsMenuSecureWipe:    "Защитить и затереть оригинал",
		idsMenuSecureRename:  "Защитить со случайным именем",
		idsMenuUnsecure:      "Вернуть оригинал",
		idsMenuUnsecureDel:   "Вернуть оригинал и удалить контейнер",
		idsMenuUnsecureStart: "Вернуть оригинал и открыть",
		idsMenuWipe:          "Затереть этот файл",
		idsMenuCheck:         "Проверить этот файл",
		idsMenuInfo:          "Информация",
		idsMenuOpenAssistant: "Открыть в ИИ-ассистенте",
		idsFdsecType:         "Защищённый контейнер FileDO",
		idsFdsecOpenVerb:     "Вернуть оригинал и открыть в FileDO",
		idsFddType:           "Контейнер диска FileDO",
		idsFddMount:          "Подключить в FileDO",
		idsFddMountRO:        "Подключить только для чтения",
		idsFddUnmount:        "Отключить",
		idsFddInfo:           "Сведения",
		idsFddVerify:         "Проверить",
		idsFddCompact:        "Сжать",
		idsFddPassword:       "Сменить пароль",
		idsFddSeal:           "Запечатать копию",
		idsFddExport:         "Экспорт",
		idsCommanderOpen:     "Открыть в FileDO Commander",
	},
	"uk": {
		idsMenuSecure:        "Захистити",
		idsMenuSecureDel:     "Захистити та видалити оригінал",
		idsMenuSecureWipe:    "Захистити та затерти оригінал",
		idsMenuSecureRename:  "Захистити з випадковим ім'ям",
		idsMenuUnsecure:      "Повернути оригінал",
		idsMenuUnsecureDel:   "Повернути оригінал та видалити контейнер",
		idsMenuUnsecureStart: "Повернути оригінал та відкрити",
		idsMenuWipe:          "Затерти цей файл",
		idsMenuCheck:         "Перевірити цей файл",
		idsMenuInfo:          "Інформація",
		idsMenuOpenAssistant: "Відкрити в ШІ-асистенті",
		idsFdsecType:         "Захищений контейнер FileDO",
		idsFdsecOpenVerb:     "Повернути оригінал та відкрити у FileDO",
		idsFddType:           "Контейнер диска FileDO",
		idsFddMount:          "Підключити у FileDO",
		idsFddMountRO:        "Підключити лише для читання",
		idsFddUnmount:        "Відключити",
		idsFddInfo:           "Відомості",
		idsFddVerify:         "Перевірити",
		idsFddCompact:        "Стиснути",
		idsFddPassword:       "Змінити пароль",
		idsFddSeal:           "Запечатати копію",
		idsFddExport:         "Експорт",
		idsCommanderOpen:     "Відкрити у FileDO Commander",
	},
	"de": {
		idsMenuSecure:        "Schützen",
		idsMenuSecureDel:     "Schützen und Original löschen",
		idsMenuSecureWipe:    "Schützen und Original sicher löschen",
		idsMenuSecureRename:  "Mit zufälligem Namen schützen",
		idsMenuUnsecure:      "Original zurückholen",
		idsMenuUnsecureDel:   "Original zurückholen und Container löschen",
		idsMenuUnsecureStart: "Original zurückholen und öffnen",
		idsMenuWipe:          "Diese Datei sicher löschen",
		idsMenuCheck:         "Diese Datei prüfen",
		idsMenuInfo:          "Info",
		idsMenuOpenAssistant: "In KI-Assistent öffnen",
		idsFdsecType:         "Sicherer FileDO-Container",
		idsFdsecOpenVerb:     "Original mit FileDO zurückholen und öffnen",
		idsFddType:           "FileDO-Datenträgercontainer",
		idsFddMount:          "Mit FileDO einbinden",
		idsFddMountRO:        "Schreibgeschützt einbinden",
		idsFddUnmount:        "Trennen",
		idsFddInfo:           "Informationen",
		idsFddVerify:         "Prüfen",
		idsFddCompact:        "Verkleinern",
		idsFddPassword:       "Passwort ändern",
		idsFddSeal:           "Versiegeln",
		idsFddExport:         "Exportieren",
		idsCommanderOpen:     "In FileDO Commander öffnen",
	},
	"fr": {
		idsMenuSecure:        "Protéger",
		idsMenuSecureDel:     "Protéger et supprimer l'original",
		idsMenuSecureWipe:    "Protéger et effacer l'original définitivement",
		idsMenuSecureRename:  "Protéger sous un nom aléatoire",
		idsMenuUnsecure:      "Récupérer l'original",
		idsMenuUnsecureDel:   "Récupérer l'original et supprimer le conteneur",
		idsMenuUnsecureStart: "Récupérer l'original et ouvrir",
		idsMenuWipe:          "Effacer ce fichier définitivement",
		idsMenuCheck:         "Vérifier ce fichier",
		idsMenuInfo:          "Infos",
		idsMenuOpenAssistant: "Ouvrir dans l'assistant IA",
		idsFdsecType:         "Conteneur sécurisé FileDO",
		idsFdsecOpenVerb:     "Récupérer l'original et ouvrir avec FileDO",
		idsFddType:           "Conteneur de disque FileDO",
		idsFddMount:          "Monter avec FileDO",
		idsFddMountRO:        "Monter en lecture seule",
		idsFddUnmount:        "Démonter",
		idsFddInfo:           "Informations",
		idsFddVerify:         "Vérifier",
		idsFddCompact:        "Compacter",
		idsFddPassword:       "Changer le mot de passe",
		idsFddSeal:           "Sceller",
		idsFddExport:         "Exporter",
		idsCommanderOpen:     "Ouvrir dans FileDO Commander",
	},
}

func shellSupportedLang(code string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(code))
	if _, ok := shellLocalizedStrings[norm]; ok {
		return norm, true
	}
	return "", false
}

// shellLangFromLANGID matches a Win32 LANGID by PRIMARYLANGID so regional
// variants (en-GB, de-AT, fr-CA, etc.) resolve to the matching shipped locale.
func shellLangFromLANGID(id uint16) (string, bool) {
	switch id & 0x03FF {
	case 0x09: // LANG_ENGLISH
		return "en", true
	case 0x19: // LANG_RUSSIAN
		return "ru", true
	case 0x22: // LANG_UKRAINIAN
		return "uk", true
	case 0x07: // LANG_GERMAN
		return "de", true
	case 0x0C: // LANG_FRENCH
		return "fr", true
	default:
		return "", false
	}
}

func shellGuiLangSetting() (string, bool) {
	keyPath := shellSettingsKeyDefault
	if seam := os.Getenv(shellSettingsKeyEnv); seam != "" {
		keyPath = seam
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE)
	if err != nil {
		return "", false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(shellGuiLangValue)
	if err != nil {
		return "", false
	}
	return shellSupportedLang(v)
}

func shellSystemUILang() string {
	if seam := os.Getenv(shellUILangEnv); seam != "" {
		if lang, ok := shellSupportedLang(seam); ok {
			return lang
		}
		return "en"
	}
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage")
	if proc.Find() != nil {
		return "en"
	}
	r, _, _ := proc.Call()
	if lang, ok := shellLangFromLANGID(uint16(r)); ok {
		return lang
	}
	return "en"
}

// shellUILang picks HKCU\Software\FileDO\GuiLang, else Windows UI language via
// GetUserDefaultUILanguage, else English.
func shellUILang() string {
	if lang, ok := shellGuiLangSetting(); ok {
		return lang
	}
	return shellSystemUILang()
}

func shellMuiDLLPath(exe string) (string, bool) {
	dll := filepath.Join(filepath.Dir(exe), shellMuiDLLName)
	return dll, fileExistsPlain(dll)
}

func shellMuiRef(dllPath string, resID int) string {
	return "@" + dllPath + "," + strconv.Itoa(-resID)
}

func shellLocalizedText(resID int, lang, fallback string) string {
	if table, ok := shellLocalizedStrings[lang]; ok {
		if s, ok := table[resID]; ok && s != "" {
			return s
		}
	}
	if s, ok := shellLocalizedStrings["en"][resID]; ok && s != "" {
		return s
	}
	return fallback
}

// shellLabelResolver emits unquoted Win32 MUI indirect strings when
// FileDOShell.dll sits beside filedo.exe, or localized fallback strings from
// shellLocalizedStrings when the DLL is absent.
type shellLabelResolver struct {
	dllPath string
	lang    string
}

func newShellLabelResolver(exe string) shellLabelResolver {
	if dll, ok := shellMuiDLLPath(exe); ok {
		return shellLabelResolver{dllPath: dll}
	}
	return shellLabelResolver{lang: shellUILang()}
}

// muiAndDefault returns (MUIVerb/FriendlyTypeName value, (Default) value).
// In DLL mode (Default) stays plain English for legacy readers that do not call
// SHLoadIndirectString; in bare-exe mode both carry the localized text.
func (r shellLabelResolver) muiAndDefault(resID int, english string) (mui, def string) {
	if r.dllPath != "" {
		return shellMuiRef(r.dllPath, resID), english
	}
	loc := shellLocalizedText(resID, r.lang, english)
	return loc, loc
}
