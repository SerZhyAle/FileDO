// filedo_thin.cpp - Zero-CRT native C++17 Win32 console front client (FILEDO-2013, FILEDO-2028).
//
// Routes eligible one-shot --json calls to the resident per-user gateway pipe
// after verifying the pipe owner SID, server PID, terminal session ID, and
// elevation bit (FILEDO-1659 R1/R7). Any ineligible call, absent/busy pipe,
// identity or version mismatch, not_started response, or malformed frame falls
// back transparently to filedo.exe located beside this executable.
//
// Built with /NODEFAULTLIB /ENTRY:thinEntry linking libcmt.lib, libvcruntime.lib,
// kernel32.lib, and mincore.lib. Imports ONLY system DLLs: kernel32.dll and
// api-ms-win-* (no advapi32.dll, shell32.dll, bcrypt.dll, user32.dll, or ucrtbase.dll).

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif
#include <windows.h>

#include <cstdint>
#include <cstring>
#include <string_view>
#include <utility>

#include "thin_codec.h"
#include "thin_verbs_gen.h"

#ifndef FILEDO_VERSION
#define FILEDO_VERSION "dev"
#endif

extern "C" void __cdecl __security_init_cookie(void);

extern "C" {
#pragma function(strlen, wcslen)
std::size_t __cdecl strlen(const char* s) {
    return filedo_thin::slen(s);
}
std::size_t __cdecl wcslen(const wchar_t* s) {
    return filedo_thin::wlen(s);
}
void __cdecl free(void* p) {
    filedo_thin::heapFreeBytes(p);
}
}

namespace {

constexpr int kProtocolVersion = 1;
constexpr std::size_t kControlMaxFrameBytes = 1u * 1024u * 1024u;
constexpr std::size_t kDefaultMaxFrameBytes = 16u * 1024u * 1024u;
constexpr DWORD kHelloTimeoutMs = 5000;
constexpr DWORD kPipeBusyWaitMs = 20;
constexpr DWORD kCancelWriteTimeoutMs = 500;
constexpr int kExitStopped = 16;
constexpr int kExitError = 2;

// Must match agentEnvVars in cmd/filedo/no_recycle.go.
constexpr std::string_view kAgentEnvVars[] = {
    "CLAUDECODE",
    "CLAUDE_CODE_ENTRYPOINT",
    "CLAUDE_CODE_SESSION_ID",
    "ANTIGRAVITY_AGENT",
    "ANTIGRAVITY_CONVERSATION_ID",
    "CODEX_SANDBOX",
    "CODEX_CI",
    "CODEX_THREAD_ID",
    "CODEX_MANAGED_BY_NPM",
    "CODEX_INTERNAL_ORIGINATOR_OVERRIDE",
    "CURSOR_AGENT",
    "GEMINI_CLI",
    "COPILOT_CLI",
    "OPENCODE",
    "SZA_AGENT_ID",
    "FMS_AGENT_ID",
    "SZA_PASS_LEASE",
};

constexpr std::string_view kLocalExactEnvVars[] = {
    "TEMP",
    "TMP",
    "USERPROFILE",
    "LOCALAPPDATA",
    "APPDATA",
};

struct HandleGuard {
    HANDLE h = nullptr;
    explicit HandleGuard(HANDLE handle = nullptr) noexcept : h(handle) {}
    HandleGuard(const HandleGuard&) = delete;
    HandleGuard& operator=(const HandleGuard&) = delete;
    ~HandleGuard() noexcept { reset(); }
    void reset(HANDLE handle = nullptr) noexcept {
        if (h != nullptr && h != INVALID_HANDLE_VALUE) {
            CloseHandle(h);
        }
        h = handle;
    }
    bool valid() const noexcept { return h != nullptr && h != INVALID_HANDLE_VALUE; }
};

struct ProcessIdentity {
    std::uint8_t sidInline[SECURITY_MAX_SID_SIZE]{};
    DWORD sidLen = 0;
    filedo_thin::WBuf sidString;
    DWORD pid = 0;
    DWORD sessionId = 0;
    bool elevated = false;

    PSID sidPtr() const noexcept {
        return sidLen > 0 ? const_cast<std::uint8_t*>(sidInline) : nullptr;
    }
};

// Writes all bytes to stdout/stderr, handling partial writes and treating
// ERROR_BROKEN_PIPE / ERROR_NO_DATA cleanly without hanging or erroring.
void writeConsoleOrPipe(DWORD stdHandleId, const char* data, std::size_t len) noexcept {
    if (!data || len == 0) return;
    HANDLE hOut = GetStdHandle(stdHandleId);
    if (hOut == nullptr || hOut == INVALID_HANDLE_VALUE) return;

    std::size_t offset = 0;
    while (offset < len) {
        const std::size_t remaining = len - offset;
        const DWORD chunk = remaining > static_cast<std::size_t>(0x100000u)
            ? static_cast<DWORD>(0x100000u)
            : static_cast<DWORD>(remaining);
        DWORD written = 0;
        if (!WriteFile(hOut, data + offset, chunk, &written, nullptr)) {
            const DWORD err = GetLastError();
            if (err == ERROR_BROKEN_PIPE || err == ERROR_NO_DATA) {
                return;
            }
            return;
        }
        if (written == 0) return;
        offset += written;
    }
}

void writeStderrLiteral(std::string_view msg) noexcept {
    writeConsoleOrPipe(STD_ERROR_HANDLE, msg.data(), msg.size());
}

bool getEnvVarW(const wchar_t* name, filedo_thin::WBuf& out) noexcept {
    out.clear();
    wchar_t stackBuf[256];
    const DWORD got = GetEnvironmentVariableW(name, stackBuf, 256);
    if (got == 0) return false;
    if (got < 256) {
        return out.assign(stackBuf, got);
    }
    if (!out.resize(got)) return false;
    const DWORD got2 = GetEnvironmentVariableW(name, out.data(), got);
    if (got2 == 0 || got2 >= got) {
        out.clear();
        return false;
    }
    return out.resize(got2);
}

bool hasNonSpaceEnvVarW(const wchar_t* name) noexcept {
    wchar_t stackBuf[256];
    const DWORD got = GetEnvironmentVariableW(name, stackBuf, 256);
    if (got == 0) return false;
    if (got < 256) {
        return !filedo_thin::isAllWideSpace(std::wstring_view(stackBuf, got));
    }
    filedo_thin::WBuf big;
    if (!big.resize(got)) return true;  // fail safe -> fallback
    const DWORD got2 = GetEnvironmentVariableW(name, big.data(), got);
    if (got2 == 0 || got2 >= got) return false;
    return !filedo_thin::isAllWideSpace(std::wstring_view(big.data(), got2));
}

bool getCurrentDirW(filedo_thin::WBuf& out) noexcept {
    out.clear();
    wchar_t stackBuf[512];
    const DWORD got = GetCurrentDirectoryW(512, stackBuf);
    if (got == 0) return false;
    if (got < 512) {
        return out.assign(stackBuf, got);
    }
    if (!out.resize(got)) return false;
    const DWORD got2 = GetCurrentDirectoryW(got, out.data());
    if (got2 == 0 || got2 >= got) {
        out.clear();
        return false;
    }
    return out.resize(got2);
}

bool getModulePathW(filedo_thin::WBuf& out) noexcept {
    out.clear();
    wchar_t stackBuf[512];
    const DWORD n = GetModuleFileNameW(nullptr, stackBuf, 512);
    if (n > 0 && n < 512) {
        return out.assign(stackBuf, n);
    }
    if (n == 0) return false;
    DWORD cap = 1024;
    while (cap <= 32768) {
        if (!out.resize(cap)) return false;
        const DWORD n2 = GetModuleFileNameW(nullptr, out.data(), cap);
        if (n2 == 0) {
            out.clear();
            return false;
        }
        if (n2 < cap) {
            return out.resize(n2);
        }
        cap *= 2;
    }
    out.clear();
    return false;
}

BOOL WINAPI fallbackCtrlHandler(DWORD ctrlType) noexcept {
    if (ctrlType == CTRL_C_EVENT || ctrlType == CTRL_BREAK_EVENT) {
        return TRUE;
    }
    return FALSE;
}

int fallbackToFileDo() noexcept {
    filedo_thin::WBuf selfPath;
    if (!getModulePathW(selfPath)) {
        writeStderrLiteral("filedo_thin: cannot resolve executable path\n");
        return kExitError;
    }
    const std::size_t sep = filedo_thin::findLastOfW(selfPath.view(), L'\\', L'/');
    if (sep == static_cast<std::size_t>(-1)) {
        writeStderrLiteral("filedo_thin: cannot resolve sibling directory\n");
        return kExitError;
    }
    filedo_thin::WBuf targetExe;
    if (!targetExe.assign(selfPath.data(), sep + 1) || !targetExe.append(L"filedo.exe")) {
        writeStderrLiteral("filedo_thin: out of memory resolving filedo.exe\n");
        return kExitError;
    }

    const wchar_t* rawCmd = GetCommandLineW();
    filedo_thin::WBuf mutableCmd;
    if (rawCmd && *rawCmd != L'\0') {
        if (!mutableCmd.assign(rawCmd)) {
            writeStderrLiteral("filedo_thin: out of memory copying command line\n");
            return kExitError;
        }
    }

    STARTUPINFOW si{};
    si.cb = sizeof(si);
    PROCESS_INFORMATION pi{};

    SetConsoleCtrlHandler(fallbackCtrlHandler, TRUE);
    const BOOL ok = CreateProcessW(
        targetExe.c_str(),
        mutableCmd.empty() ? nullptr : mutableCmd.data(),
        nullptr,
        nullptr,
        TRUE,
        0,
        nullptr,
        nullptr,
        &si,
        &pi);
    if (!ok) {
        const DWORD err = GetLastError();
        SetConsoleCtrlHandler(fallbackCtrlHandler, FALSE);
        filedo_thin::StrBuf msg;
        msg.append("filedo_thin: cannot start filedo.exe (error ");
        filedo_thin::appendUint64(msg, err);
        msg.append(")\n");
        writeStderrLiteral(msg.view());
        return kExitError;
    }

    HandleGuard hThread(pi.hThread);
    HandleGuard hProcess(pi.hProcess);
    WaitForSingleObject(hProcess.h, INFINITE);
    DWORD exitCode = static_cast<DWORD>(kExitError);
    GetExitCodeProcess(hProcess.h, &exitCode);
    SetConsoleCtrlHandler(fallbackCtrlHandler, FALSE);
    return static_cast<int>(exitCode);
}

bool matchFlagRule(std::string_view lowTok, const filedo_thin::ThinFlagRule& rule) noexcept {
    if (filedo_thin::equalsSv(lowTok, rule.flag)) return true;
    if (rule.matchValuePrefix &&
        lowTok.size() > rule.flag.size() &&
        filedo_thin::equalsSv(filedo_thin::sliceSv(lowTok, 0, rule.flag.size()), rule.flag) &&
        lowTok.data()[rule.flag.size()] == '=') {
        return true;
    }
    return false;
}

bool isDisallowedFlag(std::string_view lowTok) noexcept {
    for (std::size_t i = 0; i < filedo_thin::kDisallowedFlagCount; ++i) {
        if (matchFlagRule(lowTok, filedo_thin::kDisallowedFlags[i])) return true;
    }
    return false;
}

bool isStdinFlag(std::string_view lowTok) noexcept {
    for (std::size_t i = 0; i < filedo_thin::kStdinFlagCount; ++i) {
        if (matchFlagRule(lowTok, filedo_thin::kStdinFlags[i])) return true;
    }
    return false;
}

bool isAllowedWrapperFlag(std::string_view lowTok) noexcept {
    for (std::size_t i = 0; i < filedo_thin::kAllowedWrapperFlagCount; ++i) {
        if (filedo_thin::equalsSv(lowTok, filedo_thin::kAllowedWrapperFlags[i])) return true;
    }
    return false;
}

bool exceedsReadTextFastPath(const filedo_thin::Arr<filedo_thin::WBuf>& argv,
                             const filedo_thin::Arr<std::size_t>& rest,
                             filedo_thin::WBuf& cwdW,
                             bool& cwdLoaded) noexcept {
    bool endOpts = false;
    filedo_thin::WBuf full;
    for (std::size_t ri = 1; ri < rest.size(); ++ri) {
        const std::wstring_view tokW = argv[rest[ri]].view();
        if (!endOpts && filedo_thin::equalsWv(tokW, L"--")) {
            endOpts = true;
            continue;
        }
        if (!endOpts && filedo_thin::equalsWv(tokW, L"-")) {
            return true;  // stdin sentinel -> fallback
        }
        if (!endOpts && !tokW.empty() && tokW.data()[0] == L'-') {
            continue;
        }
        const wchar_t* probePath = nullptr;
        if (filedo_thin::isAbsoluteWindowsPath(tokW)) {
            probePath = argv[rest[ri]].c_str();
        } else {
            if (!cwdLoaded) {
                getCurrentDirW(cwdW);
                cwdLoaded = true;
            }
            if (cwdW.empty()) {
                probePath = argv[rest[ri]].c_str();
            } else {
                full.clear();
                if (!full.append(cwdW.view())) return true;
                if (full.back() != L'\\' && full.back() != L'/') {
                    if (!full.push(L'\\')) return true;
                }
                if (!full.append(tokW)) return true;
                probePath = full.c_str();
            }
        }
        WIN32_FILE_ATTRIBUTE_DATA fad{};
        if (GetFileAttributesExW(probePath, GetFileExInfoStandard, &fad)) {
            if ((fad.dwFileAttributes & FILE_ATTRIBUTE_DIRECTORY) == 0) {
                const std::uint64_t size =
                    (static_cast<std::uint64_t>(fad.nFileSizeHigh) << 32) |
                    static_cast<std::uint64_t>(fad.nFileSizeLow);
                if (size > filedo_thin::kReadTextFastPathMaxBytes) {
                    return true;
                }
            }
        }
    }
    return false;
}

bool isLocallyEligible(const filedo_thin::Arr<filedo_thin::WBuf>& argv,
                       const filedo_thin::Arr<filedo_thin::StrBuf>& argsUtf8,
                       filedo_thin::WBuf& cwdW,
                       bool& cwdLoaded) noexcept {
    // argsUtf8 holds argv[1..].
    if (argsUtf8.empty()) return false;

    bool hasJson = false;
    bool endOpts = false;
    filedo_thin::Arr<std::size_t> rest;
    if (!rest.reserve(argsUtf8.size())) return false;

    filedo_thin::StrBuf low;
    for (std::size_t i = 0; i < argsUtf8.size(); ++i) {
        if (!endOpts && filedo_thin::equalsSv(argsUtf8[i].view(), "--")) {
            endOpts = true;
            for (std::size_t j = i; j < argsUtf8.size(); ++j) {
                if (!rest.push(j + 1)) return false;  // +1 to index argv[]
            }
            break;
        }
        if (!endOpts) {
            if (!filedo_thin::asciiLower(argsUtf8[i].view(), low)) return false;
            const std::string_view lv = low.view();
            if (filedo_thin::equalsSv(lv, "--json") || filedo_thin::equalsSv(lv, "--json=true")) {
                hasJson = true;
                continue;
            }
            if (filedo_thin::startsWithSv(lv, "--json=")) {
                return false;
            }
            if (isDisallowedFlag(lv) || isStdinFlag(lv)) {
                return false;
            }
            if (isAllowedWrapperFlag(lv)) {
                continue;
            }
        }
        if (!rest.push(i + 1)) return false;  // +1 to index argv[]
    }

    if (!hasJson || rest.empty()) return false;

    filedo_thin::StrBuf verb0;
    filedo_thin::StrBuf verb1;
    if (!filedo_thin::asciiLower(argsUtf8[rest[0] - 1].view(), verb0)) return false;
    if (rest.size() >= 2) {
        if (!filedo_thin::asciiLower(argsUtf8[rest[1] - 1].view(), verb1)) return false;
    }

    const filedo_thin::ThinVerbEntry* matched = nullptr;
    for (std::size_t i = 0; i < filedo_thin::kEligibleVerbCount; ++i) {
        const auto& entry = filedo_thin::kEligibleVerbs[i];
        if (!entry.subverb.empty()) {
            if (filedo_thin::equalsSv(entry.token, verb0.view()) &&
                rest.size() >= 2 &&
                filedo_thin::equalsSv(entry.subverb, verb1.view())) {
                matched = &entry;
                break;
            }
        } else if (filedo_thin::equalsSv(entry.token, verb0.view())) {
            matched = &entry;
            break;
        }
    }
    if (!matched && rest.size() >= 2) {
        for (std::size_t i = 0; i < filedo_thin::kEligibleVerbCount; ++i) {
            const auto& entry = filedo_thin::kEligibleVerbs[i];
            if (entry.targetFirst && entry.subverb.empty() && filedo_thin::equalsSv(entry.token, verb1.view())) {
                matched = &entry;
                break;
            }
        }
    }
    if (!matched) return false;

    if (matched->checkReadTextSize && exceedsReadTextFastPath(argv, rest, cwdW, cwdLoaded)) {
        return false;
    }
    return true;
}

bool queryTokenUserSid(HANDLE hTok, std::uint8_t outSid[SECURITY_MAX_SID_SIZE], DWORD& outLen) noexcept {
    outLen = 0;
    std::uint8_t stackBuf[256];
    DWORD needed = 0;
    if (GetTokenInformation(hTok, TokenUser, stackBuf, sizeof(stackBuf), &needed)) {
        const auto* tu = reinterpret_cast<const TOKEN_USER*>(stackBuf);
        if (!tu->User.Sid || !IsValidSid(tu->User.Sid)) return false;
        const DWORD sidLen = GetLengthSid(tu->User.Sid);
        if (sidLen == 0 || sidLen > SECURITY_MAX_SID_SIZE) return false;
        if (!CopySid(sidLen, outSid, tu->User.Sid)) return false;
        outLen = sidLen;
        return true;
    }
    if (GetLastError() != ERROR_INSUFFICIENT_BUFFER || needed == 0) return false;
    filedo_thin::Arr<std::uint8_t> heapBuf;
    if (!heapBuf.reserve(needed)) return false;
    DWORD got = 0;
    if (!GetTokenInformation(hTok, TokenUser, heapBuf.data(), needed, &got)) return false;
    const auto* tu = reinterpret_cast<const TOKEN_USER*>(heapBuf.data());
    if (!tu->User.Sid || !IsValidSid(tu->User.Sid)) return false;
    const DWORD sidLen = GetLengthSid(tu->User.Sid);
    if (sidLen == 0 || sidLen > SECURITY_MAX_SID_SIZE) return false;
    if (!CopySid(sidLen, outSid, tu->User.Sid)) return false;
    outLen = sidLen;
    return true;
}

bool queryTokenElevated(HANDLE hTok, bool& elevated) noexcept {
    TOKEN_ELEVATION te{};
    DWORD retLen = 0;
    if (!GetTokenInformation(hTok, TokenElevation, &te, sizeof(te), &retLen)) return false;
    elevated = (te.TokenIsElevated != 0);
    return true;
}

bool queryCurrentIdentity(ProcessIdentity& id) noexcept {
    // Pseudo-handle: no OpenProcessToken/CloseHandle needed for the current process.
    const HANDLE hTok = GetCurrentProcessToken();
    if (!queryTokenUserSid(hTok, id.sidInline, id.sidLen)) return false;
    if (!queryTokenElevated(hTok, id.elevated)) return false;
    if (!filedo_thin::formatSidToWide(id.sidPtr(), id.sidString)) return false;
    id.pid = GetCurrentProcessId();
    if (!ProcessIdToSessionId(id.pid, &id.sessionId)) return false;
    return true;
}

bool buildPipePath(const ProcessIdentity& id, filedo_thin::WBuf& pipePath) noexcept {
    pipePath.clear();
    filedo_thin::WBuf stateDir;
    getEnvVarW(L"FILEDO_STATE_DIR", stateDir);
    filedo_thin::WBuf suffix;
    if (!filedo_thin::stateDirScopeSuffix(stateDir.view(), suffix)) return false;

    if (!pipePath.append(L"\\\\.\\pipe\\FileDO_Gateway_")) return false;
    if (!pipePath.append(id.sidString.view())) return false;
    if (!pipePath.push(L'_')) return false;
    if (!filedo_thin::appendUint64W(pipePath, id.sessionId)) return false;
    if (!pipePath.append(id.elevated ? L"_e1" : L"_e0")) return false;
    return pipePath.append(suffix.view());
}

// R1 verification BEFORE sending any args or env over the pipe.
bool verifyPipeServer(HANDLE hPipe, const ProcessIdentity& self, DWORD& outServerPid) noexcept {
    outServerPid = 0;

    std::uint8_t sdStack[256];
    DWORD sdNeeded = 0;
    bool ownerOk = false;
    if (GetKernelObjectSecurity(hPipe, OWNER_SECURITY_INFORMATION, sdStack, sizeof(sdStack), &sdNeeded)) {
        PSID ownerSid = nullptr;
        BOOL ownerDefaulted = FALSE;
        if (GetSecurityDescriptorOwner(sdStack, &ownerSid, &ownerDefaulted) &&
            ownerSid && IsValidSid(ownerSid) && EqualSid(ownerSid, self.sidPtr())) {
            ownerOk = true;
        }
    } else if (GetLastError() == ERROR_INSUFFICIENT_BUFFER && sdNeeded > 0) {
        filedo_thin::Arr<std::uint8_t> sdHeap;
        if (!sdHeap.reserve(sdNeeded)) return false;
        DWORD got = 0;
        if (GetKernelObjectSecurity(hPipe, OWNER_SECURITY_INFORMATION, sdHeap.data(), sdNeeded, &got)) {
            PSID ownerSid = nullptr;
            BOOL ownerDefaulted = FALSE;
            if (GetSecurityDescriptorOwner(sdHeap.data(), &ownerSid, &ownerDefaulted) &&
                ownerSid && IsValidSid(ownerSid) && EqualSid(ownerSid, self.sidPtr())) {
                ownerOk = true;
            }
        }
    }
    if (!ownerOk) return false;

    ULONG serverPid = 0;
    if (!GetNamedPipeServerProcessId(hPipe, &serverPid) || serverPid == 0) return false;

    DWORD serverSessionId = 0;
    if (!ProcessIdToSessionId(serverPid, &serverSessionId) || serverSessionId != self.sessionId) {
        return false;
    }

    HandleGuard hSrv(OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, FALSE, serverPid));
    if (!hSrv.valid()) return false;

    HANDLE rawSrvTok = nullptr;
    if (!OpenProcessToken(hSrv.h, TOKEN_QUERY, &rawSrvTok)) return false;
    HandleGuard hSrvTok(rawSrvTok);

    std::uint8_t srvSid[SECURITY_MAX_SID_SIZE]{};
    DWORD srvSidLen = 0;
    bool srvElevated = false;
    if (!queryTokenUserSid(hSrvTok.h, srvSid, srvSidLen)) return false;
    if (!EqualSid(srvSid, self.sidPtr())) return false;
    if (!queryTokenElevated(hSrvTok.h, srvElevated)) return false;
    if (srvElevated != self.elevated) return false;

    outServerPid = serverPid;
    return true;
}

bool writeAllOverlapped(HANDLE hPipe, HANDLE hEvent, const char* data, std::size_t len, DWORD timeoutMs) noexcept {
    if (hEvent == nullptr || hEvent == INVALID_HANDLE_VALUE) return false;

    std::size_t offset = 0;
    while (offset < len) {
        ResetEvent(hEvent);
        OVERLAPPED ov{};
        ov.hEvent = hEvent;
        const std::size_t remaining = len - offset;
        const DWORD toWrite = remaining > static_cast<std::size_t>(0x100000u)
            ? static_cast<DWORD>(0x100000u)
            : static_cast<DWORD>(remaining);
        DWORD transferred = 0;
        if (!WriteFile(hPipe, data + offset, toWrite, &transferred, &ov)) {
            if (GetLastError() != ERROR_IO_PENDING) return false;
            const DWORD waitRes = WaitForSingleObject(hEvent, timeoutMs);
            if (waitRes != WAIT_OBJECT_0) {
                CancelIoEx(hPipe, &ov);
                DWORD dummy = 0;
                GetOverlappedResult(hPipe, &ov, &dummy, TRUE);
                return false;
            }
            if (!GetOverlappedResult(hPipe, &ov, &transferred, FALSE)) return false;
        }
        if (transferred == 0) return false;
        offset += transferred;
    }
    return true;
}

class PipeLineReader {
public:
    PipeLineReader(HANDLE hPipe, HANDLE hEvent) noexcept : hPipe_(hPipe), hEvent_(hEvent) {}

    bool readLine(filedo_thin::StrBuf& out, std::size_t maxBytes, DWORD timeoutMs) noexcept {
        out.clear();
        const ULONGLONG startTick = GetTickCount64();
        char chunk[65536];
        for (;;) {
            const std::size_t nlPos = buf_.find('\n');
            if (nlPos != static_cast<std::size_t>(-1)) {
                if (nlPos > maxBytes) return false;
                if (!out.assign(buf_.data(), nlPos)) return false;
                buf_.erasePrefix(nlPos + 1);
                return true;
            }
            if (buf_.size() > maxBytes) return false;

            DWORD waitMs = timeoutMs;
            if (timeoutMs != INFINITE) {
                const ULONGLONG elapsed = GetTickCount64() - startTick;
                if (elapsed >= timeoutMs) return false;
                waitMs = static_cast<DWORD>(timeoutMs - elapsed);
            }

            ResetEvent(hEvent_);
            OVERLAPPED ov{};
            ov.hEvent = hEvent_;
            DWORD transferred = 0;
            if (!ReadFile(hPipe_, chunk, sizeof(chunk), &transferred, &ov)) {
                const DWORD err = GetLastError();
                if (err == ERROR_IO_PENDING) {
                    const DWORD waitRes = WaitForSingleObject(hEvent_, waitMs);
                    if (waitRes != WAIT_OBJECT_0) {
                        CancelIoEx(hPipe_, &ov);
                        DWORD dummy = 0;
                        GetOverlappedResult(hPipe_, &ov, &dummy, TRUE);
                        return false;
                    }
                    if (!GetOverlappedResult(hPipe_, &ov, &transferred, FALSE)) {
                        return false;
                    }
                } else {
                    return false;
                }
            }
            if (transferred == 0) return false;
            if (buf_.size() + transferred > maxBytes + 1) return false;
            if (!buf_.append(chunk, transferred)) return false;
        }
    }

private:
    HANDLE hPipe_;
    HANDLE hEvent_;
    filedo_thin::CharBuf<char, 4096> buf_;
};

bool isRelevantEnvKey(std::string_view keyUtf8, filedo_thin::StrBuf& scratchUp) noexcept {
    if (!filedo_thin::asciiUpper(keyUtf8, scratchUp)) return false;
    const std::string_view up = scratchUp.view();
    if (filedo_thin::startsWithSv(up, "FILEDO_")) return true;
    for (std::string_view name : kLocalExactEnvVars) {
        if (filedo_thin::equalsSv(up, name)) return true;
    }
    for (std::string_view name : kAgentEnvVars) {
        if (filedo_thin::equalsSv(up, name)) return true;
    }
    return false;
}

bool appendFilteredEnvJson(filedo_thin::StrBuf& out) noexcept {
    LPWCH envBlock = GetEnvironmentStringsW();
    if (!envBlock) return true;

    bool wroteObject = false;
    filedo_thin::StrBuf keyUtf8;
    filedo_thin::StrBuf valUtf8;
    filedo_thin::StrBuf scratchUp;

    const wchar_t* p = envBlock;
    while (*p != L'\0') {
        const std::size_t len = filedo_thin::wlen(p);
        const std::wstring_view entry(p, len);
        p += len + 1;

        // Skip "=C:=..." per-drive working directory entries.
        if (entry.empty() || entry.data()[0] == L'=') continue;
        const std::size_t eq = filedo_thin::findWChar(entry, L'=');
        if (eq == static_cast<std::size_t>(-1) || eq == 0) continue;

        if (!filedo_thin::wideToUtf8(filedo_thin::sliceWv(entry, 0, eq), keyUtf8)) continue;
        if (!isRelevantEnvKey(keyUtf8.view(), scratchUp)) continue;
        if (!filedo_thin::wideToUtf8(filedo_thin::sliceWv(entry, eq + 1), valUtf8)) continue;

        if (!wroteObject) {
            if (!out.append(",\"env\":{")) {
                FreeEnvironmentStringsW(envBlock);
                return false;
            }
            wroteObject = true;
        } else if (!out.push(',')) {
            FreeEnvironmentStringsW(envBlock);
            return false;
        }
        if (!filedo_thin::appendJsonString(out, keyUtf8.view()) ||
            !out.push(':') ||
            !filedo_thin::appendJsonString(out, valUtf8.view())) {
            FreeEnvironmentStringsW(envBlock);
            return false;
        }
    }

    FreeEnvironmentStringsW(envBlock);
    if (wroteObject && !out.push('}')) return false;
    return out.ok();
}

// Cancel state guarded by CRITICAL_SECTION so the console control handler
// never writes to a closed pipe handle. Zero-initialized in .bss.
CRITICAL_SECTION g_cancelCs;
bool g_cancelCsReady = false;
HANDLE g_activePipe = nullptr;
bool g_inFlight = false;
bool g_cancelSent = false;

BOOL WINAPI thinCtrlHandler(DWORD ctrlType) noexcept {
    static constexpr char kCancelCtrlC[] =
        "{\"protocol\":1,\"type\":\"cancel\",\"id\":\"call-1\",\"cancel\":{\"reason\":\"ctrl-c\"}}\n";
    static constexpr char kCancelCtrlBreak[] =
        "{\"protocol\":1,\"type\":\"cancel\",\"id\":\"call-1\",\"cancel\":{\"reason\":\"ctrl-break\"}}\n";
    static constexpr char kCancelClose[] =
        "{\"protocol\":1,\"type\":\"cancel\",\"id\":\"call-1\",\"cancel\":{\"reason\":\"close\"}}\n";

    const char* frame = nullptr;
    std::size_t frameLen = 0;
    BOOL handled = FALSE;
    switch (ctrlType) {
        case CTRL_C_EVENT:
            frame = kCancelCtrlC;
            frameLen = sizeof(kCancelCtrlC) - 1;
            handled = TRUE;
            break;
        case CTRL_BREAK_EVENT:
            frame = kCancelCtrlBreak;
            frameLen = sizeof(kCancelCtrlBreak) - 1;
            handled = TRUE;
            break;
        case CTRL_CLOSE_EVENT:
        case CTRL_LOGOFF_EVENT:
        case CTRL_SHUTDOWN_EVENT:
            frame = kCancelClose;
            frameLen = sizeof(kCancelClose) - 1;
            handled = FALSE;
            break;
        default:
            return FALSE;
    }

    if (!g_cancelCsReady) return FALSE;
    EnterCriticalSection(&g_cancelCs);
    if (g_inFlight && g_activePipe != nullptr && g_activePipe != INVALID_HANDLE_VALUE && !g_cancelSent) {
        g_cancelSent = true;
        HandleGuard hCancelEvent(CreateEventW(nullptr, TRUE, FALSE, nullptr));
        if (hCancelEvent.valid()) {
            writeAllOverlapped(g_activePipe, hCancelEvent.h, frame, frameLen, kCancelWriteTimeoutMs);
        }
    }
    LeaveCriticalSection(&g_cancelCs);
    return handled;
}

void writeOutputFileToStdout(std::string_view pathUtf8) noexcept {
    filedo_thin::WBuf pathW;
    if (!filedo_thin::utf8ToWide(pathUtf8, pathW) || pathW.empty()) return;
    HandleGuard hFile(CreateFileW(
        pathW.c_str(), GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
        nullptr, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, nullptr));
    if (!hFile.valid()) return;
    char buf[65536];
    for (;;) {
        DWORD readBytes = 0;
        if (!ReadFile(hFile.h, buf, sizeof(buf), &readBytes, nullptr) || readBytes == 0) {
            break;
        }
        writeConsoleOrPipe(STD_OUTPUT_HANDLE, buf, readBytes);
    }
}

struct ThinResult {
    bool answered = false;
    int exitCode = 0;
};

ThinResult tryGatewayCall(const filedo_thin::Arr<filedo_thin::StrBuf>& argsUtf8,
                          filedo_thin::WBuf& cwdW,
                          bool cwdLoaded) noexcept {
    ThinResult res;
    ProcessIdentity self;
    if (!queryCurrentIdentity(self)) return res;

    filedo_thin::WBuf pipePath;
    if (!buildPipePath(self, pipePath)) return res;

    HANDLE rawPipe = INVALID_HANDLE_VALUE;
    for (int attempt = 0; attempt < 2; ++attempt) {
        rawPipe = CreateFileW(
            pipePath.c_str(),
            GENERIC_READ | GENERIC_WRITE,
            0,
            nullptr,
            OPEN_EXISTING,
            FILE_FLAG_OVERLAPPED | SECURITY_SQOS_PRESENT | SECURITY_IDENTIFICATION,
            nullptr);
        if (rawPipe != INVALID_HANDLE_VALUE) break;
        const DWORD err = GetLastError();
        if (err == ERROR_PIPE_BUSY && attempt == 0) {
            WaitNamedPipeW(pipePath.c_str(), kPipeBusyWaitMs);
            continue;
        }
        return res;
    }
    HandleGuard hPipe(rawPipe);

    DWORD serverPid = 0;
    if (!verifyPipeServer(hPipe.h, self, serverPid)) {
        return res;
    }

    // Resolve cwd and filtered environment only after pipe open + server verification succeed.
    if (!cwdLoaded) {
        getCurrentDirW(cwdW);
    }
    filedo_thin::StrBuf cwdUtf8;
    if (!filedo_thin::wideToUtf8(cwdW.view(), cwdUtf8)) return res;

    // Build and send hello frame using StrBuf (zero intermediate env allocations).
    filedo_thin::StrBuf helloFrame;
    if (!helloFrame.reserve(1024)) return res;
    helloFrame.append("{\"protocol\":1,\"type\":\"hello\",\"id\":\"hello\",\"hello\":{\"version\":");
    filedo_thin::appendJsonString(helloFrame, FILEDO_VERSION);
    helloFrame.append(",\"mode\":\"thin\",\"clientPid\":");
    filedo_thin::appendUint64(helloFrame, self.pid);
    helloFrame.append(",\"elevated\":");
    helloFrame.append(self.elevated ? "true" : "false");
    helloFrame.append(",\"cwd\":");
    filedo_thin::appendJsonString(helloFrame, cwdUtf8.view());
    if (!appendFilteredEnvJson(helloFrame)) return res;
    helloFrame.append("}}\n");
    if (!helloFrame.ok() || helloFrame.size() > kControlMaxFrameBytes) return res;

    HandleGuard hIoEvent(CreateEventW(nullptr, TRUE, FALSE, nullptr));
    if (!hIoEvent.valid()) return res;

    if (!writeAllOverlapped(hPipe.h, hIoEvent.h, helloFrame.data(), helloFrame.size(), kHelloTimeoutMs)) {
        return res;
    }

    PipeLineReader reader(hPipe.h, hIoEvent.h);
    filedo_thin::StrBuf replyLine;
    if (!reader.readLine(replyLine, kControlMaxFrameBytes, kHelloTimeoutMs)) {
        return res;
    }
    filedo_thin::JsonValue helloReply;
    if (!filedo_thin::parseJsonObject(replyLine.view(), helloReply)) return res;

    std::int64_t proto = 0;
    std::string_view frameType;
    bool ok = false;
    if (!helloReply.getInt("protocol", proto) || proto != kProtocolVersion) return res;
    if (!helloReply.getStringView("type", frameType) || !filedo_thin::equalsSv(frameType, "hello_ok")) return res;
    if (!helloReply.getBool("ok", ok) || !ok) return res;

    const filedo_thin::JsonValue* helloOk = helloReply.getObject("helloOk");
    if (!helloOk) return res;
    std::string_view srvVersion;
    bool srvElevated = false;
    std::int64_t srvPidReply = 0;
    if (!helloOk->getStringView("version", srvVersion) || !filedo_thin::equalsSv(srvVersion, FILEDO_VERSION)) return res;
    if (!helloOk->getBool("elevated", srvElevated) || srvElevated != self.elevated) return res;
    if (!helloOk->getInt("serverPid", srvPidReply) ||
        srvPidReply <= 0 ||
        static_cast<DWORD>(srvPidReply) != serverPid) {
        return res;
    }

    // Build engine_call frame.
    filedo_thin::StrBuf callFrame;
    if (!callFrame.reserve(256 + cwdUtf8.size())) return res;
    callFrame.append("{\"protocol\":1,\"type\":\"engine_call\",\"id\":\"call-1\",\"engineCall\":{\"argv\":[");
    for (std::size_t i = 0; i < argsUtf8.size(); ++i) {
        if (i > 0) callFrame.push(',');
        filedo_thin::appendJsonString(callFrame, argsUtf8[i].view());
    }
    callFrame.append("],\"workingDir\":");
    filedo_thin::appendJsonString(callFrame, cwdUtf8.view());
    callFrame.append(",\"inProcessOnly\":true}}\n");
    if (!callFrame.ok() || callFrame.size() > kDefaultMaxFrameBytes) return res;

    // Arm cancel handler before sending engine_call.
    InitializeCriticalSection(&g_cancelCs);
    g_cancelCsReady = true;
    EnterCriticalSection(&g_cancelCs);
    g_activePipe = hPipe.h;
    g_inFlight = true;
    g_cancelSent = false;
    LeaveCriticalSection(&g_cancelCs);
    SetConsoleCtrlHandler(thinCtrlHandler, TRUE);

    auto disarmCancel = [&]() noexcept -> bool {
        EnterCriticalSection(&g_cancelCs);
        g_inFlight = false;
        g_activePipe = nullptr;
        const bool wasCancelled = g_cancelSent;
        LeaveCriticalSection(&g_cancelCs);
        SetConsoleCtrlHandler(thinCtrlHandler, FALSE);
        g_cancelCsReady = false;
        DeleteCriticalSection(&g_cancelCs);
        return wasCancelled;
    };

    if (!writeAllOverlapped(hPipe.h, hIoEvent.h, callFrame.data(), callFrame.size(), kHelloTimeoutMs)) {
        const bool wasCancelled = disarmCancel();
        if (wasCancelled) {
            res.answered = true;
            res.exitCode = kExitStopped;
        }
        return res;
    }

    filedo_thin::StrBuf resultLine;
    const bool readOk = reader.readLine(resultLine, kDefaultMaxFrameBytes, INFINITE);
    const bool wasCancelled = disarmCancel();

    if (!readOk) {
        if (wasCancelled) {
            res.answered = true;
            res.exitCode = kExitStopped;
        }
        return res;
    }

    filedo_thin::JsonValue resultFrame;
    if (!filedo_thin::parseJsonObject(resultLine.view(), resultFrame)) {
        if (wasCancelled) {
            res.answered = true;
            res.exitCode = kExitStopped;
        }
        return res;
    }

    std::int64_t rProto = 0;
    std::string_view rType;
    std::string_view rId;
    bool rOk = false;
    if (!resultFrame.getInt("protocol", rProto) || rProto != kProtocolVersion ||
        !resultFrame.getStringView("type", rType) || !filedo_thin::equalsSv(rType, "engine_result") ||
        !resultFrame.getStringView("id", rId) || !filedo_thin::equalsSv(rId, "call-1") ||
        !resultFrame.getBool("ok", rOk)) {
        if (wasCancelled) {
            res.answered = true;
            res.exitCode = kExitStopped;
        }
        return res;
    }

    if (!rOk) {
        std::string_view errorCode;
        resultFrame.getStringView("errorCode", errorCode);
        if (filedo_thin::equalsSv(errorCode, "not_started") && !wasCancelled) {
            return res;  // Transparent fallback to filedo.exe.
        }
        if (filedo_thin::equalsSv(errorCode, "cancelled") || wasCancelled) {
            res.answered = true;
            res.exitCode = kExitStopped;
            return res;
        }
        std::string_view errMsg;
        if (resultFrame.getStringView("error", errMsg) && !errMsg.empty()) {
            writeStderrLiteral(errMsg);
            if (errMsg.data()[errMsg.size() - 1] != '\n') writeStderrLiteral("\n");
        }
        res.answered = true;
        res.exitCode = kExitError;
        return res;
    }

    const filedo_thin::JsonValue* er = resultFrame.getObject("engineResult");
    if (!er) {
        if (wasCancelled) {
            res.answered = true;
            res.exitCode = kExitStopped;
        }
        return res;
    }

    std::int64_t exitCode = 0;
    if (!er->getInt("exitCode", exitCode)) {
        if (wasCancelled) {
            res.answered = true;
            res.exitCode = kExitStopped;
        }
        return res;
    }

    std::string_view stdoutData;
    std::string_view stderrData;
    std::string_view stdoutFile;
    er->getStringView("stdout", stdoutData);
    er->getStringView("stderr", stderrData);
    er->getStringView("stdoutFile", stdoutFile);

    if (!stdoutData.empty()) {
        writeConsoleOrPipe(STD_OUTPUT_HANDLE, stdoutData.data(), stdoutData.size());
    } else if (!stdoutFile.empty()) {
        writeOutputFileToStdout(stdoutFile);
    }
    if (!stderrData.empty()) {
        writeConsoleOrPipe(STD_ERROR_HANDLE, stderrData.data(), stderrData.size());
    }

    res.answered = true;
    res.exitCode = static_cast<int>(exitCode);
    return res;
}

int thinMain() noexcept {
    // R7 startup hardening: restrict DLL loading to System32 before doing any work.
    SetDefaultDllDirectories(LOAD_LIBRARY_SEARCH_SYSTEM32);

    // Piped or redirected-file stdin bypasses thin mode immediately.
    HANDLE hIn = GetStdHandle(STD_INPUT_HANDLE);
    if (hIn != nullptr && hIn != INVALID_HANDLE_VALUE) {
        const DWORD inType = GetFileType(hIn);
        if (inType == FILE_TYPE_PIPE || inType == FILE_TYPE_DISK) {
            return fallbackToFileDo();
        }
    }

    // Run identity overrides bind run-card/history identity in main.go.
    if (hasNonSpaceEnvVarW(L"FILEDO_RUN_ID") || hasNonSpaceEnvVarW(L"FILEDO_ORIGIN")) {
        return fallbackToFileDo();
    }

    filedo_thin::Arr<filedo_thin::WBuf> argv;
    if (!filedo_thin::tokenizeCommandLineW(GetCommandLineW(), argv) || argv.size() < 2) {
        return fallbackToFileDo();
    }

    filedo_thin::Arr<filedo_thin::StrBuf> argsUtf8;
    if (!argsUtf8.reserve(argv.size() - 1)) {
        return fallbackToFileDo();
    }
    for (std::size_t i = 1; i < argv.size(); ++i) {
        filedo_thin::StrBuf u;
        if (!filedo_thin::wideToUtf8(argv[i].view(), u) || !argsUtf8.push(std::move(u))) {
            return fallbackToFileDo();
        }
    }

    filedo_thin::WBuf cwdW;
    bool cwdLoaded = false;
    if (!isLocallyEligible(argv, argsUtf8, cwdW, cwdLoaded)) {
        return fallbackToFileDo();
    }

    const ThinResult result = tryGatewayCall(argsUtf8, cwdW, cwdLoaded);
    if (result.answered) {
        return result.exitCode;
    }
    return fallbackToFileDo();
}

}  // namespace

extern "C" void __stdcall thinEntry() {
    __security_init_cookie();
    ExitProcess(static_cast<UINT>(thinMain()));
}
