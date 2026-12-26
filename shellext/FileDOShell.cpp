// FileDOShell.dll - the "File DO.." group in the Windows 11 first-level context
// menu (spec SP-0020). The Store package declares it through
// desktop4:FileExplorerContextMenus and a com:SurrogateServer class
// (msix/AppxManifest.xml), so Explorer reaches it only in the packaged build.
//
// It is code Explorer calls on every right-click, so it does one thing: hand
// the clicked path to filedo.exe. It never opens, reads or classifies a file,
// it loads nothing Explorer does not already have (static CRT, kernel32 and
// ole32 only), and it keeps no state beyond a reference count.
//
// The menus are the classic registration's menus, entry for entry. The tables
// below mirror fdsecMenuItems and fdsecFolderMenuItems in
// cmd/filedo/fdsec_register.go - key, label, arguments and separators - and
// TestShellExtMenuMatchesClassic / TestShellExtFolderMenuMatchesClassic read
// this file to hold them together. Change one, change both, in the same commit.

#include <windows.h>
#include <shobjidl_core.h>
#include <ocidl.h>
#include <shlguid.h>
#include <new>
#include "menu_strings.h"

namespace {

// The class Explorer creates. It is the one identity of this handler and is
// declared twice in the package manifest (the verb and the COM class); change
// it and an update leaves Explorer pointing at a class that is gone.
// {7B369FE8-B2BC-41EA-AA71-5427ACAD6E8E}
const CLSID CLSID_FileDOCommand = {0x7b369fe8, 0xb2bc, 0x41ea, {0xaa, 0x71, 0x54, 0x27, 0xac, 0xad, 0x6e, 0x8e}};

// The folder-only class Explorer creates for Directory items (FILEDO-0756). It
// is declared twice in the package manifest (the Directory verb and the COM
// class); change it and an update leaves Explorer pointing at a class that is
// gone.
// {727B2D6B-0BEE-422E-BAF8-8085577CE853}
const CLSID CLSID_FileDOFolderCommand = {0x727b2d6b, 0x0bee, 0x422e, {0xba, 0xf8, 0x80, 0x85, 0x57, 0x7c, 0xe8, 0x53}};

// The top-level Commander class Explorer creates for Directory,
// Directory\Background, and Drive items (FILEDO-0873). It is declared on those
// three verbs and as a COM class in the package manifest; change it and an
// update leaves Explorer pointing at a class that is gone.
// {13E9F19E-AC2A-45F0-BBA6-96020B46920B}
const CLSID CLSID_FileDOCommanderCommand = {0x13e9f19e, 0xac2a, 0x45f0, {0xbb, 0xa6, 0x96, 0x02, 0x0b, 0x46, 0x92, 0x0b}};

const wchar_t kGroupLabel[] = L"File DO..";
const wchar_t kExeName[] = L"filedo.exe";
const wchar_t kIconExe[] = L"filedo_win.exe";
const wchar_t kCommanderExeName[] = L"filedo_commander.exe";
const wchar_t kCommanderLabel[] = L"Open in FileDO Commander";
const wchar_t kCommanderRegKey[] = L"Software\\FileDO";
const wchar_t kCommanderRegValue[] = L"CommanderPath";
// fdsecPauseFlag and fdsecNoHistoryFlag: every classic command line ends in
// these two, so every command line here does too.
const wchar_t kSuffix[] = L" --pause --no-history";
const wchar_t kContainerExt[] = L".fd-sec";
constexpr int kContainerExtLen = 7;
static_assert(sizeof(kContainerExt) / sizeof(kContainerExt[0]) - 1 == kContainerExtLen, "kContainerExtLen mismatch");

struct MenuEntry {
    const wchar_t* key;
    const wchar_t* label;
    const wchar_t* args;  // "%1" is where the clicked path goes, as in the registry
    bool separator;       // a line above the entry (ECF_SEPARATORBEFORE there)
    const wchar_t* icon;  // ICON-SET meaning: icons\<icon>.ico beside the DLL (SP-0016 T8)
    bool containerOnly;   // hidden unless at least one selected item has a .fd-sec extension
    UINT titleResId;      // RT_STRING resource ID in menu_strings.rc (FILEDO-0868)
};

// BEGIN MENU TABLE (read by cmd/filedo/shellext_contract_test.go)
const MenuEntry kEntries[] = {
    {L"10Secure", L"Secure", L"\"%1\" secure", false, L"action.secure", false, IDS_MENU_SECURE},
    {L"20SecureDel", L"Secure and delete original", L"\"%1\" secure del -y", false, L"action.secure", false, IDS_MENU_SECURE_DEL},
    {L"30SecureWipe", L"Secure and wipe original", L"\"%1\" secure wipe", false, L"action.secure", false, IDS_MENU_SECURE_WIPE},
    {L"40SecureRename", L"Secure with a random name", L"\"%1\" secure rename", false, L"action.secure", false, IDS_MENU_SECURE_RENAME},
    {L"50Unsecure", L"Unsecure", L"\"%1\" unsecure", true, L"action.unsecure", true, IDS_MENU_UNSECURE},
    {L"60UnsecureDel", L"Unsecure and delete container", L"\"%1\" unsecure del -y", false, L"action.unsecure", true, IDS_MENU_UNSECURE_DEL},
    {L"65UnsecureStart", L"Unsecure and start", L"\"%1\" unsecure start", false, L"action.unsecure", true, IDS_MENU_UNSECURE_START},
    {L"70Wipe", L"Wipe this file", L"file \"%1\" wipe", true, L"action.wipe", false, IDS_MENU_WIPE},
    {L"80Check", L"Check this file", L"check \"%1\"", false, L"action.verify", false, IDS_MENU_CHECK},
    {L"90Info", L"Info", L"file \"%1\" info", false, L"app.info", false, IDS_MENU_INFO},
};
// END MENU TABLE

const int kEntryCount = sizeof(kEntries) / sizeof(kEntries[0]);

// BEGIN FOLDER MENU TABLE (read by cmd/filedo/shellext_contract_test.go)
const MenuEntry kFolderEntries[] = {
    {L"10OpenAssistant", L"Open in AI assistant", L"assistant \"%1\"", false, L"nav.open-external", false, IDS_MENU_OPEN_ASSISTANT},
};
// END FOLDER MENU TABLE

const int kFolderEntryCount = sizeof(kFolderEntries) / sizeof(kFolderEntries[0]);

LONG g_objects = 0;
LONG g_locks = 0;
HMODULE g_module = nullptr;

// A growable wide string on the process heap: enough for one command line,
// without pulling a container library into Explorer's address space.
class WBuf {
public:
    WBuf() = default;
    WBuf(const WBuf&) = delete;
    WBuf& operator=(const WBuf&) = delete;
    ~WBuf() { if (p_) HeapFree(GetProcessHeap(), 0, p_); }

    bool Append(const wchar_t* s, size_t n) {
        if (!Reserve(len_ + n + 1)) return false;
        CopyMemory(p_ + len_, s, n * sizeof(wchar_t));
        len_ += n;
        p_[len_] = L'\0';
        return true;
    }
    bool Append(const wchar_t* s) { return Append(s, lstrlenW(s)); }
    wchar_t* Get() { return p_; }
    size_t Len() const { return len_; }
    void Truncate(size_t n) { if (p_ && n < len_) { len_ = n; p_[n] = L'\0'; } }
    void Swap(WBuf& other) {
        wchar_t* tp = p_; p_ = other.p_; other.p_ = tp;
        size_t tl = len_; len_ = other.len_; other.len_ = tl;
        size_t tc = cap_; cap_ = other.cap_; other.cap_ = tc;
    }

private:
    bool Reserve(size_t want) {
        if (want <= cap_) return true;
        size_t cap = cap_ ? cap_ : 64;
        while (cap < want) cap *= 2;
        void* q = p_ ? HeapReAlloc(GetProcessHeap(), 0, p_, cap * sizeof(wchar_t))
                     : HeapAlloc(GetProcessHeap(), 0, cap * sizeof(wchar_t));
        if (!q) return false;
        p_ = static_cast<wchar_t*>(q);
        cap_ = cap;
        return true;
    }
    wchar_t* p_ = nullptr;
    size_t len_ = 0;
    size_t cap_ = 0;
};

// ModuleDir is the folder this DLL was loaded from - the package's install
// folder, where filedo.exe and filedo_win.exe sit beside it. Nothing is looked
// up on PATH: the entry runs the exe of the package that declared it.
bool ModuleDir(WBuf& out) {
    DWORD cap = MAX_PATH;
    for (;;) {
        void* raw = HeapAlloc(GetProcessHeap(), 0, cap * sizeof(wchar_t));
        if (!raw) return false;
        wchar_t* buf = static_cast<wchar_t*>(raw);
        DWORD n = GetModuleFileNameW(g_module, buf, cap);
        if (n == 0) { HeapFree(GetProcessHeap(), 0, buf); return false; }
        if (n < cap) {
            DWORD cut = n;
            while (cut > 0 && buf[cut - 1] != L'\\') --cut;
            bool ok = cut > 0 && out.Append(buf, cut);  // keeps the trailing backslash
            HeapFree(GetProcessHeap(), 0, buf);
            return ok;
        }
        HeapFree(GetProcessHeap(), 0, buf);
        if (cap >= 32768) return false;
        cap *= 2;
    }
}

constexpr LANGID kLangEnUS = MAKELANGID(LANG_ENGLISH, SUBLANG_ENGLISH_US);
constexpr LANGID kLangRuRU = MAKELANGID(LANG_RUSSIAN, SUBLANG_RUSSIAN_RUSSIA);
constexpr LANGID kLangUkUA = MAKELANGID(LANG_UKRAINIAN, SUBLANG_UKRAINIAN_UKRAINE);
constexpr LANGID kLangDeDE = MAKELANGID(LANG_GERMAN, SUBLANG_GERMAN);
constexpr LANGID kLangFrFR = MAKELANGID(LANG_FRENCH, SUBLANG_FRENCH);
static_assert(kLangEnUS == 0x0409, "en-US LANGID mismatch");
static_assert(kLangRuRU == 0x0419, "ru-RU LANGID mismatch");
static_assert(kLangUkUA == 0x0422, "uk-UA LANGID mismatch");
static_assert(kLangDeDE == 0x0407, "de-DE LANGID mismatch");
static_assert(kLangFrFR == 0x040C, "fr-FR LANGID mismatch");

LANGID MatchSupportedLang(WORD id) {
    switch (PRIMARYLANGID(id)) {
        case LANG_ENGLISH:   return kLangEnUS;
        case LANG_RUSSIAN:   return kLangRuRU;
        case LANG_UKRAINIAN: return kLangUkUA;
        case LANG_GERMAN:    return kLangDeDE;
        case LANG_FRENCH:    return kLangFrFR;
        default:             return 0;
    }
}

// ResolveUILangId picks the first shipped FileDO UI language matching the user's
// preferred Windows UI languages (handles regional variants via PRIMARYLANGID),
// falling back to en-US (0x0409). Uses kernel32.dll only, with zero file I/O.
LANGID ResolveUILangId() {
    ULONG numLangs = 0;
    ULONG cch = 0;
    if (!GetUserPreferredUILanguages(MUI_LANGUAGE_ID, &numLangs, nullptr, &cch) || cch == 0 || cch > 4096) {
        return kLangEnUS;
    }
    wchar_t* buf = static_cast<wchar_t*>(HeapAlloc(GetProcessHeap(), 0, static_cast<size_t>(cch) * sizeof(wchar_t)));
    if (!buf) return kLangEnUS;
    LANGID result = kLangEnUS;
    if (GetUserPreferredUILanguages(MUI_LANGUAGE_ID, &numLangs, buf, &cch)) {
        const wchar_t* p = buf;
        const wchar_t* end = buf + cch;
        while (p < end && *p != L'\0') {
            WORD id = 0;
            int digits = 0;
            while (p < end && *p != L'\0') {
                wchar_t ch = *p++;
                int d = -1;
                if (ch >= L'0' && ch <= L'9') d = ch - L'0';
                else if (ch >= L'a' && ch <= L'f') d = 10 + (ch - L'a');
                else if (ch >= L'A' && ch <= L'F') d = 10 + (ch - L'A');
                if (d < 0 || digits >= 4) { digits = -1; break; }
                id = static_cast<WORD>((id << 4) | d);
                ++digits;
            }
            if (digits >= 1 && digits <= 4) {
                LANGID matched = MatchSupportedLang(id);
                if (matched != 0) {
                    result = matched;
                    break;
                }
            }
            while (p < end && *p != L'\0') ++p;
            if (p < end) ++p;
        }
    }
    HeapFree(GetProcessHeap(), 0, buf);
    return result;
}

// LoadStringFromLang reads one RT_STRING entry directly from this DLL's resources
// via kernel32.dll (avoiding user32.dll string loaders) and returns S_OK, S_FALSE if
// absent or empty, or E_OUTOFMEMORY. RT_STRING blocks hold 16 length-prefixed
// UTF-16 entries indexed by block (id >> 4) + 1 and slot (id & 0x0F).
HRESULT LoadStringFromLang(UINT resId, LANGID langId, LPWSTR* out) {
    if (!g_module || !out) return S_FALSE;
    WORD blockId = static_cast<WORD>((resId >> 4) + 1);
    UINT slot = resId & 0x0Fu;
    HRSRC hrsrc = FindResourceExW(g_module, RT_STRING, MAKEINTRESOURCEW(blockId), langId);
    if (!hrsrc) return S_FALSE;
    DWORD sizeBytes = SizeofResource(g_module, hrsrc);
    if (sizeBytes < sizeof(WORD)) return S_FALSE;
    HGLOBAL hglob = LoadResource(g_module, hrsrc);
    if (!hglob) return S_FALSE;
    const WORD* words = static_cast<const WORD*>(LockResource(hglob));
    if (!words) return S_FALSE;
    size_t totalWords = sizeBytes / sizeof(WORD);
    size_t pos = 0;
    for (UINT i = 0; i <= slot; ++i) {
        if (pos >= totalWords) return S_FALSE;
        WORD len = words[pos++];
        if (len > totalWords - pos) return S_FALSE;
        if (i == slot) {
            if (len == 0) return S_FALSE;
            size_t bytes = (static_cast<size_t>(len) + 1) * sizeof(wchar_t);
            void* p = CoTaskMemAlloc(bytes);
            if (!p) return E_OUTOFMEMORY;
            CopyMemory(p, words + pos, static_cast<size_t>(len) * sizeof(wchar_t));
            static_cast<wchar_t*>(p)[len] = L'\0';
            *out = static_cast<LPWSTR>(p);
            return S_OK;
        }
        pos += len;
    }
    return S_FALSE;
}

HRESULT DupString(const wchar_t* s, LPWSTR* out) {
    *out = nullptr;
    size_t bytes = (lstrlenW(s) + 1) * sizeof(wchar_t);
    void* p = CoTaskMemAlloc(bytes);
    if (!p) return E_OUTOFMEMORY;
    CopyMemory(p, s, bytes);
    *out = static_cast<LPWSTR>(p);
    return S_OK;
}

// Case-insensitive ASCII suffix check against ".fd-sec" with zero file I/O
// (preserving SP-0020 no-I/O and FDSEC-FORMAT no-marker rules).
bool HasContainerExtension(const wchar_t* name) {
    if (!name) return false;
    int len = lstrlenW(name);
    if (len < kContainerExtLen) return false;
    const wchar_t* tail = name + (len - kContainerExtLen);
    for (int i = 0; i < kContainerExtLen; ++i) {
        wchar_t c = tail[i];
        if (c >= L'A' && c <= L'Z') c = static_cast<wchar_t>(c + (L'a' - L'A'));
        if (c != kContainerExt[i]) return false;
    }
    return true;
}

// Inspect selected item paths via SIGDN_FILESYSPATH (no disk reads) so
// Explorer's "Hide extensions for known file types" setting cannot strip
// .fd-sec and hide container-only entries.
bool SelectionHasContainer(IShellItemArray* items) {
    if (!items) return false;
    DWORD count = 0;
    if (FAILED(items->GetCount(&count))) return false;
    for (DWORD i = 0; i < count; ++i) {
        IShellItem* item = nullptr;
        if (FAILED(items->GetItemAt(i, &item))) continue;
        LPWSTR path = nullptr;
        bool match = false;
        if (SUCCEEDED(item->GetDisplayName(SIGDN_FILESYSPATH, &path)) && path) {
            match = HasContainerExtension(path);
            CoTaskMemFree(path);
        }
        item->Release();
        if (match) return true;
    }
    return false;
}

// Launch runs one classic command line for one file: "<exe>" <args> --pause
// --no-history, with %1 replaced by the path. A new console, because the
// operation may ask for a password and --pause holds the window open on its
// answer; the file's own folder as the working directory, as a registry verb
// gets it.
void Launch(const wchar_t* dir, const MenuEntry& e, const wchar_t* path) {
    WBuf exe, cmd, cwd;
    if (!exe.Append(dir) || !exe.Append(kExeName)) return;
    if (!cmd.Append(L"\"") || !cmd.Append(exe.Get()) || !cmd.Append(L"\" ")) return;
    for (const wchar_t* a = e.args; *a;) {
        if (a[0] == L'%' && a[1] == L'1') {
            if (!cmd.Append(path)) return;
            a += 2;
        } else {
            if (!cmd.Append(a, 1)) return;
            ++a;
        }
    }
    if (!cmd.Append(kSuffix)) return;

    const wchar_t* workDir = nullptr;
    if (cwd.Append(path)) {
        size_t cut = cwd.Len();
        while (cut > 0 && cwd.Get()[cut - 1] != L'\\') --cut;
        if (cut > 0) {
            // A drive root keeps its backslash ("C:\"); any other folder drops it.
            cwd.Truncate(cut > 3 ? cut - 1 : cut);
            workDir = cwd.Get();
        }
    }

    STARTUPINFOW si = {};
    si.cb = sizeof(si);
    PROCESS_INFORMATION pi = {};
    if (CreateProcessW(exe.Get(), cmd.Get(), nullptr, nullptr, FALSE,
                       CREATE_NEW_CONSOLE | CREATE_UNICODE_ENVIRONMENT, nullptr, workDir, &si, &pi)) {
        CloseHandle(pi.hThread);
        CloseHandle(pi.hProcess);
    }
}

// ResolveActiveFolderPath obtains the active Explorer folder on
// Directory\Background clicks (when IShellItemArray is null or empty) via
// direct COM calls only - avoiding shlwapi.dll / shell32.dll helpers so the
// DLL keeps its kernel32.dll / ole32.dll import contract. IPersistFolder2 is
// intentionally omitted because PIDL-to-path conversion pulls in shell32.dll.
bool ResolveActiveFolderPath(IUnknown* site, LPWSTR* outPath) {
    if (!site || !outPath) return false;
    *outPath = nullptr;
    IServiceProvider* sp = nullptr;
    if (FAILED(site->QueryInterface(IID_IServiceProvider, reinterpret_cast<void**>(&sp))) || !sp) {
        return false;
    }
    IShellBrowser* browser = nullptr;
    HRESULT hr = sp->QueryService(SID_STopLevelBrowser, IID_IShellBrowser, reinterpret_cast<void**>(&browser));
    sp->Release();
    if (FAILED(hr) || !browser) return false;

    IShellView* view = nullptr;
    hr = browser->QueryActiveShellView(&view);
    browser->Release();
    if (FAILED(hr) || !view) return false;

    IFolderView* folderView = nullptr;
    hr = view->QueryInterface(IID_IFolderView, reinterpret_cast<void**>(&folderView));
    view->Release();
    if (FAILED(hr) || !folderView) return false;

    IShellItem* folderItem = nullptr;
    hr = folderView->GetFolder(IID_IShellItem, reinterpret_cast<void**>(&folderItem));
    folderView->Release();
    if (FAILED(hr) || !folderItem) return false;

    hr = folderItem->GetDisplayName(SIGDN_FILESYSPATH, outPath);
    folderItem->Release();
    if (FAILED(hr) || !*outPath) {
        if (*outPath) {
            CoTaskMemFree(*outPath);
            *outPath = nullptr;
        }
        return false;
    }
    return true;
}

// FileExistsPlain checks for a regular (non-directory) file via kernel32.dll only.
bool FileExistsPlain(const wchar_t* path) {
    if (!path || path[0] == L'\0') return false;
    DWORD attrs = GetFileAttributesW(path);
    return attrs != INVALID_FILE_ATTRIBUTES && (attrs & FILE_ATTRIBUTE_DIRECTORY) == 0;
}

// ReadCommanderPathFromRegistry reads HKLM\Software\FileDO\CommanderPath (64-bit
// view) using dynamic advapi32.dll resolution so dumpbin /dependents stays
// strictly kernel32.dll and ole32.dll.
bool ReadCommanderPathFromRegistry(WBuf& outDir) {
    HMODULE adv = LoadLibraryW(L"advapi32.dll");
    if (!adv) return false;
    using RegGetValueWFn = LONG (WINAPI *)(HKEY, LPCWSTR, LPCWSTR, DWORD, LPDWORD, PVOID, LPDWORD);
    auto regGetValueW = reinterpret_cast<RegGetValueWFn>(
        reinterpret_cast<void*>(GetProcAddress(adv, "RegGetValueW")));
    if (!regGetValueW) {
        FreeLibrary(adv);
        return false;
    }

    const DWORD flags = RRF_RT_REG_SZ | RRF_SUBKEY_WOW6464KEY;
    DWORD bytes = 0;
    LONG status = regGetValueW(HKEY_LOCAL_MACHINE, kCommanderRegKey, kCommanderRegValue,
                               flags, nullptr, nullptr, &bytes);
    if (status != ERROR_SUCCESS || bytes < sizeof(wchar_t) || bytes > 32768u * sizeof(wchar_t)) {
        FreeLibrary(adv);
        return false;
    }

    size_t bufChars = (static_cast<size_t>(bytes) + sizeof(wchar_t) - 1) / sizeof(wchar_t) + 1;
    wchar_t* buf = static_cast<wchar_t*>(HeapAlloc(GetProcessHeap(), HEAP_ZERO_MEMORY, bufChars * sizeof(wchar_t)));
    if (!buf) {
        FreeLibrary(adv);
        return false;
    }

    DWORD gotBytes = static_cast<DWORD>(bufChars * sizeof(wchar_t));
    status = regGetValueW(HKEY_LOCAL_MACHINE, kCommanderRegKey, kCommanderRegValue,
                          flags, nullptr, buf, &gotBytes);
    FreeLibrary(adv);
    if (status != ERROR_SUCCESS) {
        HeapFree(GetProcessHeap(), 0, buf);
        return false;
    }
    buf[bufChars - 1] = L'\0';

    size_t start = 0;
    size_t end = static_cast<size_t>(lstrlenW(buf));
    while (start < end && (buf[start] == L' ' || buf[start] == L'\t' || buf[start] == L'\r' || buf[start] == L'\n')) {
        ++start;
    }
    while (end > start && (buf[end - 1] == L' ' || buf[end - 1] == L'\t' || buf[end - 1] == L'\r' || buf[end - 1] == L'\n')) {
        --end;
    }

    bool ok = false;
    if (end > start) {
        WBuf dir;
        if (dir.Append(buf + start, end - start)) {
            wchar_t last = dir.Get()[dir.Len() - 1];
            if (last == L'\\' || last == L'/' || dir.Append(L"\\")) {
                outDir.Swap(dir);
                ok = true;
            }
        }
    }
    HeapFree(GetProcessHeap(), 0, buf);
    return ok;
}

// ResolveCommanderExe checks ModuleDir\filedo_commander.exe first (Store MSIX
// layout, avoiding registry access when side-by-side) and falls back to
// HKLM\Software\FileDO\CommanderPath (MSI configurable COMMANDERFOLDER layout).
bool ResolveCommanderExe(WBuf& outExe) {
    WBuf cand;
    if (ModuleDir(cand) && cand.Append(kCommanderExeName) && FileExistsPlain(cand.Get())) {
        outExe.Swap(cand);
        return true;
    }
    WBuf regDir;
    if (ReadCommanderPathFromRegistry(regDir) && regDir.Append(kCommanderExeName) &&
        FileExistsPlain(regDir.Get())) {
        outExe.Swap(regDir);
        return true;
    }
    return false;
}

// LaunchCommander starts FileDO Commander directly on one folder path without
// console suffix flags or a new console (GUI process, matching
// CommanderFolderVerb in packaging/wix/FileDO.wxs). lpCurrentDirectory is
// nullptr so Commander does not hold a handle blocking folder rename or eject.
void LaunchCommander(const wchar_t* exePath, const wchar_t* path) {
    if (!exePath || exePath[0] == L'\0' || !path || path[0] == L'\0') return;
    WBuf cmd;
    if (!cmd.Append(L"\"") || !cmd.Append(exePath) || !cmd.Append(L"\" \"") ||
        !cmd.Append(path) || !cmd.Append(L"\"")) return;

    STARTUPINFOW si = {};
    si.cb = sizeof(si);
    PROCESS_INFORMATION pi = {};
    if (CreateProcessW(exePath, cmd.Get(), nullptr, nullptr, FALSE,
                       CREATE_UNICODE_ENVIRONMENT, nullptr, nullptr, &si, &pi)) {
        CloseHandle(pi.hThread);
        CloseHandle(pi.hProcess);
    }
}

// CommanderCommand is the single top-level "Open in FileDO Commander" entry
// for Directory, Directory\Background, and Drive items (FILEDO-0873).
class CommanderCommand final : public IExplorerCommand, public IObjectWithSite {
public:
    CommanderCommand() : ref_(1), site_(nullptr) {
        InterlockedIncrement(&g_objects);
    }

    // IUnknown
    IFACEMETHODIMP QueryInterface(REFIID riid, void** ppv) override {
        if (!ppv) return E_POINTER;
        if (riid == IID_IUnknown || riid == IID_IExplorerCommand) {
            *ppv = static_cast<IExplorerCommand*>(this);
            AddRef();
            return S_OK;
        }
        if (riid == IID_IObjectWithSite) {
            *ppv = static_cast<IObjectWithSite*>(this);
            AddRef();
            return S_OK;
        }
        *ppv = nullptr;
        return E_NOINTERFACE;
    }
    IFACEMETHODIMP_(ULONG) AddRef() override { return InterlockedIncrement(&ref_); }
    IFACEMETHODIMP_(ULONG) Release() override {
        LONG n = InterlockedDecrement(&ref_);
        if (n == 0) delete this;
        return n;
    }

    // IObjectWithSite
    IFACEMETHODIMP SetSite(IUnknown* pUnkSite) override {
        if (pUnkSite) pUnkSite->AddRef();
        if (site_) site_->Release();
        site_ = pUnkSite;
        return S_OK;
    }
    IFACEMETHODIMP GetSite(REFIID riid, void** ppvSite) override {
        if (!ppvSite) return E_POINTER;
        *ppvSite = nullptr;
        if (!site_) return E_FAIL;
        return site_->QueryInterface(riid, ppvSite);
    }

    // IExplorerCommand
    IFACEMETHODIMP GetTitle(IShellItemArray*, LPWSTR* name) override {
        if (!name) return E_POINTER;
        *name = nullptr;
        LANGID langId = ResolveUILangId();
        HRESULT hr = LoadStringFromLang(IDS_COMMANDER_OPEN, langId, name);
        if (hr == S_OK || hr == E_OUTOFMEMORY) return hr;
        if (langId != kLangEnUS) {
            hr = LoadStringFromLang(IDS_COMMANDER_OPEN, kLangEnUS, name);
            if (hr == S_OK || hr == E_OUTOFMEMORY) return hr;
        }
        return DupString(kCommanderLabel, name);
    }
    IFACEMETHODIMP GetIcon(IShellItemArray*, LPWSTR* icon) override {
        if (!icon) return E_POINTER;
        *icon = nullptr;
        WBuf s;
        if (!ResolveCommanderExe(s)) return E_FAIL;
        if (!s.Append(L",0")) return E_OUTOFMEMORY;
        return DupString(s.Get(), icon);
    }
    IFACEMETHODIMP GetToolTip(IShellItemArray*, LPWSTR* tip) override {
        if (tip) *tip = nullptr;
        return E_NOTIMPL;
    }
    IFACEMETHODIMP GetCanonicalName(GUID* guid) override {
        if (!guid) return E_POINTER;
        *guid = GUID_NULL;
        return S_OK;
    }
    IFACEMETHODIMP GetState(IShellItemArray*, BOOL, EXPCMDSTATE* state) override {
        if (!state) return E_POINTER;
        WBuf exe;
        *state = ResolveCommanderExe(exe) ? ECS_ENABLED : ECS_HIDDEN;
        return S_OK;
    }
    IFACEMETHODIMP Invoke(IShellItemArray* items, IBindCtx*) override {
        WBuf exe;
        if (!ResolveCommanderExe(exe)) return S_OK;
        DWORD count = 0;
        if (items && SUCCEEDED(items->GetCount(&count)) && count > 0) {
            for (DWORD i = 0; i < count; ++i) {
                IShellItem* item = nullptr;
                if (FAILED(items->GetItemAt(i, &item))) continue;
                LPWSTR path = nullptr;
                if (SUCCEEDED(item->GetDisplayName(SIGDN_FILESYSPATH, &path)) && path) {
                    LaunchCommander(exe.Get(), path);
                    CoTaskMemFree(path);
                }
                item->Release();
            }
            return S_OK;
        }
        LPWSTR activePath = nullptr;
        if (ResolveActiveFolderPath(site_, &activePath) && activePath) {
            LaunchCommander(exe.Get(), activePath);
            CoTaskMemFree(activePath);
        }
        return S_OK;
    }
    IFACEMETHODIMP GetFlags(EXPCMDFLAGS* flags) override {
        if (!flags) return E_POINTER;
        *flags = ECF_DEFAULT;
        return S_OK;
    }
    IFACEMETHODIMP EnumSubCommands(IEnumExplorerCommand** out) override {
        if (out) *out = nullptr;
        return E_NOTIMPL;
    }

private:
    ~CommanderCommand() {
        if (site_) site_->Release();
        InterlockedDecrement(&g_objects);
    }
    LONG ref_;
    IUnknown* site_;
};

// Command is one node of the menu: the group (index -1), an entry (0..n-1),
// or a separator line. One class for all three keeps the vtable in one place.
class Command final : public IExplorerCommand {
public:
    enum Kind { Group, Entry, Separator };

    Command(Kind kind, int index, const MenuEntry* entries, int entryCount)
        : ref_(1), kind_(kind), index_(index), entries_(entries), entryCount_(entryCount) {
        InterlockedIncrement(&g_objects);
    }

    // IUnknown
    IFACEMETHODIMP QueryInterface(REFIID riid, void** ppv) override {
        if (!ppv) return E_POINTER;
        if (riid == IID_IUnknown || riid == IID_IExplorerCommand) {
            *ppv = static_cast<IExplorerCommand*>(this);
            AddRef();
            return S_OK;
        }
        *ppv = nullptr;
        return E_NOINTERFACE;
    }
    IFACEMETHODIMP_(ULONG) AddRef() override { return InterlockedIncrement(&ref_); }
    IFACEMETHODIMP_(ULONG) Release() override {
        LONG n = InterlockedDecrement(&ref_);
        if (n == 0) delete this;
        return n;
    }

    // IExplorerCommand
    IFACEMETHODIMP GetTitle(IShellItemArray*, LPWSTR* name) override {
        if (!name) return E_POINTER;
        *name = nullptr;
        if (kind_ == Separator) return E_NOTIMPL;
        if (kind_ == Group) return DupString(kGroupLabel, name);
        if (index_ < 0 || index_ >= entryCount_) return E_INVALIDARG;
        const MenuEntry& entry = entries_[index_];
        LANGID langId = ResolveUILangId();
        HRESULT hr = LoadStringFromLang(entry.titleResId, langId, name);
        if (hr == S_OK || hr == E_OUTOFMEMORY) return hr;
        if (langId != kLangEnUS) {
            hr = LoadStringFromLang(entry.titleResId, kLangEnUS, name);
            if (hr == S_OK || hr == E_OUTOFMEMORY) return hr;
        }
        return DupString(entry.label, name);
    }
    IFACEMETHODIMP GetIcon(IShellItemArray*, LPWSTR* icon) override {
        if (!icon) return E_POINTER;
        *icon = nullptr;
        if (kind_ == Separator) return E_NOTIMPL;
        // The group carries the product mark; an entry carries its meaning's glyph, never the
        // mark (ICON-SET rule 7, ICON-RENDER rule 9). The package always ships icons\.
        WBuf s;
        bool ok = kind_ == Group
            ? ModuleDir(s) && s.Append(kIconExe) && s.Append(L",0")
            : ModuleDir(s) && s.Append(L"icons\\") && s.Append(entries_[index_].icon) && s.Append(L".ico");
        if (!ok) return E_OUTOFMEMORY;
        return DupString(s.Get(), icon);
    }
    IFACEMETHODIMP GetToolTip(IShellItemArray*, LPWSTR* tip) override {
        if (tip) *tip = nullptr;
        return E_NOTIMPL;
    }
    IFACEMETHODIMP GetCanonicalName(GUID* guid) override {
        if (!guid) return E_POINTER;
        *guid = GUID_NULL;
        return S_OK;
    }
    // The group is always enabled; container-only entries and the separator
    // directly before them are hidden unless at least one selected item ends
    // in .fd-sec (case-insensitive), inspecting only the item path with zero
    // file I/O (SP-0020 no-I/O and FDSEC-FORMAT no-marker rules).
    IFACEMETHODIMP GetState(IShellItemArray* items, BOOL, EXPCMDSTATE* state) override {
        if (!state) return E_POINTER;
        if ((kind_ == Entry || kind_ == Separator) && index_ >= 0 && index_ < entryCount_ &&
            entries_[index_].containerOnly) {
            *state = SelectionHasContainer(items) ? ECS_ENABLED : ECS_HIDDEN;
            return S_OK;
        }
        *state = ECS_ENABLED;
        return S_OK;
    }
    IFACEMETHODIMP Invoke(IShellItemArray* items, IBindCtx*) override {
        if (kind_ != Entry || !items) return S_OK;
        WBuf dir;
        if (!ModuleDir(dir)) return E_OUTOFMEMORY;
        DWORD count = 0;
        if (FAILED(items->GetCount(&count))) return S_OK;
        // One process per selected file, as MultiSelectModel=Player gives the
        // classic entry: each file is its own operation and its own console.
        for (DWORD i = 0; i < count; ++i) {
            IShellItem* item = nullptr;
            if (FAILED(items->GetItemAt(i, &item))) continue;
            LPWSTR path = nullptr;
            if (SUCCEEDED(item->GetDisplayName(SIGDN_FILESYSPATH, &path))) {
                Launch(dir.Get(), entries_[index_], path);
                CoTaskMemFree(path);
            }
            item->Release();
        }
        return S_OK;
    }
    IFACEMETHODIMP GetFlags(EXPCMDFLAGS* flags) override {
        if (!flags) return E_POINTER;
        *flags = kind_ == Group ? ECF_HASSUBCOMMANDS : kind_ == Separator ? ECF_ISSEPARATOR : ECF_DEFAULT;
        return S_OK;
    }
    IFACEMETHODIMP EnumSubCommands(IEnumExplorerCommand** out) override;

private:
    ~Command() { InterlockedDecrement(&g_objects); }
    LONG ref_;
    Kind kind_;
    int index_;
    const MenuEntry* entries_;
    int entryCount_;
};

// SubCommands enumerates the group: every entry, with a separator node in
// front of each entry the classic registration draws a line above.
class SubCommands final : public IEnumExplorerCommand {
public:
    SubCommands(const MenuEntry* entries, int entryCount)
        : ref_(1), pos_(0), entries_(entries), entryCount_(entryCount) {
        InterlockedIncrement(&g_objects);
    }

    IFACEMETHODIMP QueryInterface(REFIID riid, void** ppv) override {
        if (!ppv) return E_POINTER;
        if (riid == IID_IUnknown || riid == IID_IEnumExplorerCommand) {
            *ppv = static_cast<IEnumExplorerCommand*>(this);
            AddRef();
            return S_OK;
        }
        *ppv = nullptr;
        return E_NOINTERFACE;
    }
    IFACEMETHODIMP_(ULONG) AddRef() override { return InterlockedIncrement(&ref_); }
    IFACEMETHODIMP_(ULONG) Release() override {
        LONG n = InterlockedDecrement(&ref_);
        if (n == 0) delete this;
        return n;
    }

    // Positions run over twice the entry count: an even slot is the separator
    // that may stand before entry pos/2, an odd slot is the entry itself.
    IFACEMETHODIMP Next(ULONG want, IExplorerCommand** out, ULONG* got) override {
        if (!out) return E_POINTER;
        ULONG n = 0;
        while (n < want && pos_ < 2 * entryCount_) {
            int slot = pos_++;
            int idx = slot / 2;
            Command* c = nullptr;
            if (slot % 2 == 0) {
                if (!entries_[idx].separator || idx == 0) continue;
                c = new (std::nothrow) Command(Command::Separator, idx, entries_, entryCount_);
            } else {
                c = new (std::nothrow) Command(Command::Entry, idx, entries_, entryCount_);
            }
            if (!c) {
                for (ULONG i = 0; i < n; ++i) { out[i]->Release(); out[i] = nullptr; }
                if (got) *got = 0;
                return E_OUTOFMEMORY;
            }
            out[n++] = c;
        }
        if (got) *got = n;
        return n == want ? S_OK : S_FALSE;
    }
    IFACEMETHODIMP Skip(ULONG count) override {
        IExplorerCommand* c = nullptr;
        for (ULONG i = 0; i < count; ++i) {
            ULONG got = 0;
            if (Next(1, &c, &got) != S_OK) return S_FALSE;
            c->Release();
        }
        return S_OK;
    }
    IFACEMETHODIMP Reset() override { pos_ = 0; return S_OK; }
    IFACEMETHODIMP Clone(IEnumExplorerCommand** out) override {
        if (out) *out = nullptr;
        return E_NOTIMPL;
    }

private:
    ~SubCommands() { InterlockedDecrement(&g_objects); }
    LONG ref_;
    int pos_;
    const MenuEntry* entries_;
    int entryCount_;
};

IFACEMETHODIMP Command::EnumSubCommands(IEnumExplorerCommand** out) {
    if (!out) return E_POINTER;
    *out = nullptr;
    if (kind_ != Group) return E_NOTIMPL;
    SubCommands* e = new (std::nothrow) SubCommands(entries_, entryCount_);
    if (!e) return E_OUTOFMEMORY;
    *out = e;
    return S_OK;
}

class Factory final : public IClassFactory {
public:
    Factory(const MenuEntry* entries, int entryCount) : entries_(entries), entryCount_(entryCount) {}

    IFACEMETHODIMP QueryInterface(REFIID riid, void** ppv) override {
        if (!ppv) return E_POINTER;
        if (riid == IID_IUnknown || riid == IID_IClassFactory) {
            *ppv = static_cast<IClassFactory*>(this);
            AddRef();
            return S_OK;
        }
        *ppv = nullptr;
        return E_NOINTERFACE;
    }
    // The factory is a static object; its lifetime is the module's.
    IFACEMETHODIMP_(ULONG) AddRef() override { return 2; }
    IFACEMETHODIMP_(ULONG) Release() override { return 1; }

    IFACEMETHODIMP CreateInstance(IUnknown* outer, REFIID riid, void** ppv) override {
        if (!ppv) return E_POINTER;
        *ppv = nullptr;
        if (outer) return CLASS_E_NOAGGREGATION;
        Command* c = new (std::nothrow) Command(Command::Group, -1, entries_, entryCount_);
        if (!c) return E_OUTOFMEMORY;
        HRESULT hr = c->QueryInterface(riid, ppv);
        c->Release();
        return hr;
    }
    IFACEMETHODIMP LockServer(BOOL lock) override {
        if (lock) InterlockedIncrement(&g_locks); else InterlockedDecrement(&g_locks);
        return S_OK;
    }

private:
    const MenuEntry* entries_;
    int entryCount_;
};

class CommanderFactory final : public IClassFactory {
public:
    IFACEMETHODIMP QueryInterface(REFIID riid, void** ppv) override {
        if (!ppv) return E_POINTER;
        if (riid == IID_IUnknown || riid == IID_IClassFactory) {
            *ppv = static_cast<IClassFactory*>(this);
            AddRef();
            return S_OK;
        }
        *ppv = nullptr;
        return E_NOINTERFACE;
    }
    IFACEMETHODIMP_(ULONG) AddRef() override { return 2; }
    IFACEMETHODIMP_(ULONG) Release() override { return 1; }

    IFACEMETHODIMP CreateInstance(IUnknown* outer, REFIID riid, void** ppv) override {
        if (!ppv) return E_POINTER;
        *ppv = nullptr;
        if (outer) return CLASS_E_NOAGGREGATION;
        CommanderCommand* c = new (std::nothrow) CommanderCommand();
        if (!c) return E_OUTOFMEMORY;
        HRESULT hr = c->QueryInterface(riid, ppv);
        c->Release();
        return hr;
    }
    IFACEMETHODIMP LockServer(BOOL lock) override {
        if (lock) InterlockedIncrement(&g_locks); else InterlockedDecrement(&g_locks);
        return S_OK;
    }
};

Factory g_fileFactory(kEntries, kEntryCount);
Factory g_folderFactory(kFolderEntries, kFolderEntryCount);
CommanderFactory g_commanderFactory;

}  // namespace

extern "C" BOOL WINAPI DllMain(HINSTANCE instance, DWORD reason, LPVOID) {
    if (reason == DLL_PROCESS_ATTACH) {
        g_module = instance;
        DisableThreadLibraryCalls(instance);
    }
    return TRUE;
}

STDAPI DllGetClassObject(REFCLSID clsid, REFIID riid, void** ppv) {
    if (!ppv) return E_POINTER;
    *ppv = nullptr;
    if (clsid == CLSID_FileDOCommand) return g_fileFactory.QueryInterface(riid, ppv);
    if (clsid == CLSID_FileDOFolderCommand) return g_folderFactory.QueryInterface(riid, ppv);
    if (clsid == CLSID_FileDOCommanderCommand) return g_commanderFactory.QueryInterface(riid, ppv);
    return CLASS_E_CLASSNOTAVAILABLE;
}

STDAPI DllCanUnloadNow() {
    return (g_objects == 0 && g_locks == 0) ? S_OK : S_FALSE;
}
